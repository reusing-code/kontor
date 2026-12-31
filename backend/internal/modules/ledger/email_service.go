package ledger

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/cryptoutil"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/fx"
	"github.com/reusing-code/kontor/backend/internal/llm"
)

// errMessageParse is returned by a message loader that fetched the message but
// could not parse it; the parser's own error can quote header text.
var errMessageParse = errors.New("could not parse message")

var (
	ErrEmailFolderMissing   = errors.New("choose a folder to scan")
	ErrEmailLLMDisabled     = errors.New("the LLM is not configured")
	ErrEmailScanRunning     = errors.New("a scan of this account is already running")
	ErrEmailPasswordMissing = errors.New("no stored email password; edit the account and re-enter the password")
	ErrIMAP                 = errors.New("imap")
	ErrIMAPLogin            = errors.New("imap login failed")
	ErrIMAPFolder           = errors.New("imap folder could not be selected")
	// ErrIMAPLoginDisabled: the server announced LOGINDISABLED, so LOGIN was
	// not sent.
	ErrIMAPLoginDisabled = errors.New("imap login is disabled on this connection")
	// ErrIMAPStartTLSUnavailable: the server does not announce STARTTLS or
	// refused it; nothing is sent in clear text then.
	ErrIMAPStartTLSUnavailable = errors.New("imap server does not offer starttls")
)

func imapError(err error) error {
	return fmt.Errorf("%w: %w", ErrIMAP, err)
}

type UploadedMessage struct {
	Filename  string
	Reader    io.Reader
	MessageID string
}

type EmailService struct {
	store     *Store
	extractor llm.Extractor
	rates     fx.Rates
	logger    *slog.Logger

	scanMu  sync.Mutex
	scans   map[uuid.UUID]LedgerEmailScanStatus
	baseCtx context.Context
	wg      *sync.WaitGroup
	// autoResume is set when the scheduler runs and continues partial scans.
	autoResume bool
	// maxExtractionFailures is the number of unusable answers after which a
	// message is ignored.
	maxExtractionFailures int
	// actions moves or deletes processed messages in the mailbox.
	actions *emailActions
	// tlsConfig is the base TLS config of the connections (tests set
	// RootCAs); nil uses the system roots.
	tlsConfig *tls.Config
	// classifier and drafts run the entry side of the scan: messages worth a
	// contract, purchase or vehicle cost entry become drafts of the draft
	// inbox. Without them only the order side runs.
	classifier *extraction.Classifier
	drafts     *drafts.Store
	// now is the date the classifier gets as today.
	now func() time.Time
}

// NewEmailService accepts nil rates (no currency conversion) and a nil logger.
func NewEmailService(s *Store, extractor llm.Extractor, rates fx.Rates, logger *slog.Logger) *EmailService {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if rates == nil {
		rates = fx.Disabled{}
	}
	return &EmailService{
		store: s, extractor: extractor, rates: rates, logger: logger, maxExtractionFailures: defaultMaxExtractionFailures,
		scans: map[uuid.UUID]LedgerEmailScanStatus{}, baseCtx: context.Background(), wg: &sync.WaitGroup{},
		actions: newEmailActions(s, logger), now: time.Now,
	}
}

// SetEntrySide enables the entry side of the scan: the classifier proposes
// drafts in draftStore.
func (s *EmailService) SetEntrySide(classifier *extraction.Classifier, draftStore *drafts.Store) {
	s.classifier, s.drafts = classifier, draftStore
}

// RetryMailboxActions tries the mailbox actions of an account again that the
// server refused, given-up ones included. The mailbox work runs in the
// background; what fails is left to the next scan.
func (s *EmailService) RetryMailboxActions(ctx context.Context, userID string, accountID uuid.UUID) error {
	if err := s.store.RetryLedgerEmailPending(ctx, userID, accountID); err != nil {
		return err
	}
	s.actions.Kick(userID, accountID)
	return nil
}

// SetMaxExtractionFailures overrides the default limit; values below 1 are ignored.
func (s *EmailService) SetMaxExtractionFailures(n int) {
	if n >= 1 {
		s.maxExtractionFailures = n
	}
}

// CanScan reports why a scan cannot start, before anything is downloaded.
func (s *EmailService) CanScan(account LedgerEmailAccount, needFolder bool) error {
	if needFolder && account.Folder == "" {
		return ErrEmailFolderMissing
	}
	if !s.extractor.Enabled() {
		return ErrEmailLLMDisabled
	}
	return nil
}

func (s *EmailService) ScanUploadedMessages(ctx context.Context, userID string, account LedgerEmailAccount, files []UploadedMessage) (LedgerEmailScanResult, error) {
	result := newScanResult()
	if err := s.CanScan(account, false); err != nil {
		return result, err
	}
	if _, ok := s.beginScan(account.ID, EmailScanTriggerUpload); !ok {
		return result, ErrEmailScanRunning
	}
	err := s.processUploads(ctx, userID, account, files, &result)
	s.endScan(ctx, userID, account, result, err)
	return result, err
}

func (s *EmailService) processUploads(ctx context.Context, userID string, account LedgerEmailAccount, files []UploadedMessage, result *LedgerEmailScanResult) error {
	msgs := make([]emailMessage, 0, len(files))
	for _, file := range files {
		result.EmailsScanned++
		raw, err := io.ReadAll(file.Reader)
		if err != nil {
			warn(result, file.Filename, "could not read file")
			continue
		}
		parsed, err := parseMessage(bytes.NewReader(raw))
		if err != nil {
			warn(result, file.Filename, "could not parse message")
			continue
		}
		if parsed.MessageID == "" {
			parsed.MessageID = strings.TrimSpace(file.MessageID)
		}
		msgs = append(msgs, emailMessage{
			Label:  file.Filename,
			Key:    emailDedupKey(parsed.MessageID, headerBlock(raw)),
			Header: parsed,
			Load:   func() (ParsedEmail, error) { return parsed, nil },
		})
	}
	return s.processMessages(ctx, userID, account, msgs, result)
}

// ScanMailbox scans the account's folder and blocks until the scan ended.
func (s *EmailService) ScanMailbox(ctx context.Context, userID string, account LedgerEmailAccount, password string) (LedgerEmailScanResult, error) {
	return s.scanMailbox(ctx, userID, account, password, nil)
}

// scanMailbox is ScanMailbox with a callback that records the outcome while
// the account's scan slot is still held (see runScan).
func (s *EmailService) scanMailbox(ctx context.Context, userID string, account LedgerEmailAccount, password string, record func(LedgerEmailScanResult, error)) (LedgerEmailScanResult, error) {
	if err := s.CanScan(account, true); err != nil {
		return newScanResult(), err
	}
	if _, ok := s.beginScan(account.ID, EmailScanTriggerScheduled); !ok {
		return newScanResult(), ErrEmailScanRunning
	}
	return s.runScan(ctx, userID, account, password, record)
}

func (s *EmailService) scanFolder(ctx context.Context, userID string, account LedgerEmailAccount, password string) (LedgerEmailScanResult, error) {
	result := newScanResult()
	result.cursor = account.ScanCursor
	client, err := openMailbox(account, password, account.Folder, s.tlsConfig)
	if err != nil {
		return result, err
	}
	defer client.Close()
	defer client.Logout()
	err = s.scanSelected(ctx, client, userID, account, &result)
	// the connection is still usable: act on what this and earlier scans
	// processed; a failure is a warning and does not change the scan's outcome
	if ctx.Err() == nil && !errors.Is(err, ErrIMAP) {
		warnings, actionErr := s.actions.drain(ctx, client, userID, account.ID)
		result.Warnings = append(result.Warnings, warnings...)
		if actionErr != nil {
			s.logger.Warn("mailbox actions stopped early", "userID", userID, "accountID", account.ID)
			result.Warnings = append(result.Warnings, "processed messages could not all be moved or deleted in the mailbox; tried again next time")
		}
		s.publishScan(account.ID, &result)
	}
	return result, err
}

// nextPage returns the oldest maxFetchedMessages UIDs after the cursor,
// ascending, and whether more follow.
func nextPage(uids []uint32, cursor *emailScanCursor) (page []uint32, more bool) {
	page = slices.Sorted(slices.Values(uids))
	if cursor != nil {
		page = slices.DeleteFunc(page, func(uid uint32) bool { return uid <= cursor.UID })
	}
	if len(page) > maxFetchedMessages {
		return page[:maxFetchedMessages], true
	}
	return page, false
}

// scanSelected scans the next page of matching messages in the selected
// folder of the account.
func (s *EmailService) scanSelected(ctx context.Context, client *imapClient, userID string, account LedgerEmailAccount, result *LedgerEmailScanResult) error {
	searchSince := account.ScanSince
	if account.LastScanAt != nil {
		lastScan := account.LastScanAt.Add(-48 * time.Hour).Format("2006-01-02")
		if searchSince == "" || lastScan > searchSince {
			searchSince = lastScan
		}
	}
	if result.cursor != nil && result.cursor.UIDValidity != client.UIDValidity() {
		result.cursor = nil
	}
	uids, err := client.SearchSince(searchSince)
	if err != nil {
		return imapError(err)
	}
	page, more := nextPage(uids, result.cursor)
	msgs, err := listMessages(ctx, client, page, headerListing{
		ignored: func(uidKey string) (bool, error) {
			return s.store.HasLedgerEmailSeen(ctx, userID, account.ID, uidKey)
		},
		unreadable: func(uidKey, label string) error {
			return s.handleUnreadable(ctx, userID, account.ID, emailMessage{Key: uidKey, Label: label}, "could not read message headers", result)
		},
		warn: func(label, reason string) { warn(result, label, reason) },
		fetched: func() {
			result.EmailsScanned++
			s.publishScan(account.ID, result)
		},
	})
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrIMAP) {
			result.Partial = true
		}
		return err
	}
	if err := s.processMessages(ctx, userID, account, msgs, result); err != nil || result.Partial {
		return err
	}
	result.finishPage(client.UIDValidity(), page, more)
	return nil
}

// accountPassword decrypts the stored IMAP password of the account;
// ErrEmailPasswordMissing when none is stored.
func accountPassword(account LedgerEmailAccount, key []byte) (string, error) {
	if account.EncryptedPassword == "" {
		return "", ErrEmailPasswordMissing
	}
	return cryptoutil.DecryptString(account.EncryptedPassword, key)
}

// openMailbox connects, logs in and selects the folder. The caller logs out
// and closes the client. A nil tlsConfig uses the system roots.
func openMailbox(account LedgerEmailAccount, password, folder string, tlsConfig *tls.Config) (*imapClient, error) {
	client, err := newIMAPClient(account.IMAPHost, account.IMAPPort, account.Security, tlsConfig)
	if err != nil {
		return nil, imapError(err)
	}
	if err := client.Login(account.Username, password); err != nil {
		client.Close()
		return nil, imapError(err)
	}
	if err := client.SelectFolder(folder); err != nil {
		client.Logout()
		client.Close()
		return nil, imapError(err)
	}
	return client, nil
}

// headerListing are the scan-specific steps of listMessages. uidKey
// ("uid:N") identifies a message before its headers are known.
type headerListing struct {
	// ignored reports a message whose headers could not be read repeatedly.
	ignored func(uidKey string) (bool, error)
	// unreadable handles headers that the server refused to deliver or that
	// cannot be parsed.
	unreadable func(uidKey, label string) error
	warn       func(label, reason string)
	// fetched runs after each header that was read.
	fetched func()
}

// listMessages fetches only the headers of the given messages, newest first,
// and returns them as candidates whose body is downloaded on Load. An IMAP
// I/O error ends the listing (the connection is unusable) and is an ErrIMAP.
func listMessages(ctx context.Context, client *imapClient, uids []uint32, h headerListing) ([]emailMessage, error) {
	msgs := make([]emailMessage, 0, len(uids))
	for i := len(uids) - 1; i >= 0; i-- {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		uid := uids[i]
		label := fmt.Sprintf("uid %d", uid)
		uidKey := fmt.Sprintf("%s%d", emailUIDKeyPrefix, uid)
		ignored, err := h.ignored(uidKey)
		if err != nil {
			return nil, err
		}
		if ignored {
			continue
		}
		raw, err := client.FetchHeader(uid)
		switch {
		case errors.Is(err, errMessageTooLarge):
			h.warn(label, "message is too large")
			continue
		case errors.Is(err, errIMAPRejected):
			if err := h.unreadable(uidKey, label); err != nil {
				return nil, err
			}
			continue
		case err != nil:
			return nil, imapError(err)
		}
		h.fetched()
		header, err := parseHeader(raw)
		if err != nil {
			if err := h.unreadable(uidKey, label); err != nil {
				return nil, err
			}
			continue
		}
		msgs = append(msgs, emailMessage{
			Label:   label,
			Key:     emailDedupKey(header.MessageID, headerBlock(raw)),
			Header:  header,
			Mailbox: &emailMailboxRef{UID: uid, UIDValidity: client.UIDValidity()},
			Load: func() (ParsedEmail, error) {
				full, err := client.FetchMessage(uid)
				if err != nil {
					return ParsedEmail{}, err
				}
				parsed, err := parseMessage(bytes.NewReader(full))
				if err != nil {
					return ParsedEmail{}, errMessageParse
				}
				return parsed, nil
			},
		})
	}
	return msgs, nil
}

// TestConnection logs in and selects the account's folder. A refused login
// is ErrIMAPLogin, a refused SELECT ErrIMAPFolder, everything else ErrIMAP.
func (s *EmailService) TestConnection(account LedgerEmailAccount, password string) error {
	client, err := newIMAPClient(account.IMAPHost, account.IMAPPort, account.Security, s.tlsConfig)
	if err != nil {
		return imapError(err)
	}
	defer client.Close()
	if err := client.Login(account.Username, password); err != nil {
		if errors.Is(err, errIMAPCommandFailed) {
			return ErrIMAPLogin
		}
		return imapError(err)
	}
	defer client.Logout()
	if account.Folder == "" {
		return nil
	}
	if err := client.SelectFolder(account.Folder); err != nil {
		if errors.Is(err, errIMAPCommandFailed) {
			return ErrIMAPFolder
		}
		return imapError(err)
	}
	return nil
}

// ListFolders returns the account's selectable IMAP folders, INBOX first.
// A refused login is ErrIMAPLogin, everything else that fails is ErrIMAP.
func (s *EmailService) ListFolders(account LedgerEmailAccount, password string) ([]string, error) {
	client, err := newIMAPClient(account.IMAPHost, account.IMAPPort, account.Security, s.tlsConfig)
	if err != nil {
		return nil, imapError(err)
	}
	defer client.Close()
	if err := client.Login(account.Username, password); err != nil {
		if errors.Is(err, errIMAPCommandFailed) {
			return nil, ErrIMAPLogin
		}
		return nil, imapError(err)
	}
	defer client.Logout()
	folders, err := client.ListFolders()
	if err != nil {
		return nil, imapError(err)
	}
	slices.SortFunc(folders, func(a, b string) int {
		if ia, ib := strings.EqualFold(a, "INBOX"), strings.EqualFold(b, "INBOX"); ia != ib {
			if ia {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
	})
	return slices.Compact(folders), nil
}

// convertOrderTotal returns the absolute order total in currency at the rate
// of the order date (today for an order without a date).
func (s *EmailService) convertOrderTotal(ctx context.Context, order LedgerEmailOrder, currency string) (LedgerEmailOrderConversion, bool) {
	date, err := time.Parse("2006-01-02", order.OrderDate)
	if err != nil {
		date = time.Now().UTC()
	}
	from := normalizeCurrency(order.Currency)
	rate, err := s.rates.Rate(ctx, from, currency, date)
	if err != nil {
		if !errors.Is(err, fx.ErrDisabled) {
			s.logger.Warn("email order not converted", "from", from, "to", currency, "error", err)
		}
		return LedgerEmailOrderConversion{}, false
	}
	total := int64(math.Round(float64(absMinor(order.TotalMinor)) * rate.Value))
	if total <= 0 {
		return LedgerEmailOrderConversion{}, false
	}
	return LedgerEmailOrderConversion{Currency: currency, TotalMinor: total, Rate: rate.Value, RateDate: rate.Date}, true
}

// ListOrderCandidates returns link candidates for an email order within its
// charge window (derived from the order); afterDays > 0 overrides the window's
// upper bound. The order total is converted into the other currencies of the
// user's ledger accounts so amounts stay comparable.
func (s *EmailService) ListOrderCandidates(ctx context.Context, userID string, orderID uuid.UUID, afterDays int) (LedgerEmailOrderCandidatesResult, error) {
	order, err := s.store.GetLedgerEmailOrder(ctx, userID, orderID)
	if err != nil {
		return LedgerEmailOrderCandidatesResult{}, err
	}
	window := matchRuleForOrder(order).Window
	if afterDays > 0 {
		window.AfterDays = afterDays
	}
	accounts, err := s.store.ListLedgerAccounts(ctx, userID)
	if err != nil {
		return LedgerEmailOrderCandidatesResult{}, err
	}
	orderCurrency := normalizeCurrency(order.Currency)
	targets := map[string]int64{orderCurrency: absMinor(order.TotalMinor)}
	var conversions []LedgerEmailOrderConversion
	var unconverted []string
	for _, account := range accounts {
		currency := normalizeCurrency(account.Currency)
		if _, done := targets[currency]; done || slices.Contains(unconverted, currency) {
			continue
		}
		conversion, ok := s.convertOrderTotal(ctx, order, currency)
		if !ok {
			unconverted = append(unconverted, currency)
			continue
		}
		targets[currency] = conversion.TotalMinor
		conversions = append(conversions, conversion)
	}
	result, err := s.store.ListLedgerEmailOrderCandidates(ctx, userID, order, window, targets)
	if err != nil {
		return result, err
	}
	sort.Slice(conversions, func(i, j int) bool { return conversions[i].Currency < conversions[j].Currency })
	sort.Strings(unconverted)
	result.Conversions = conversions
	result.UnconvertedCurrencies = unconverted
	return result, nil
}

// maxUndatedOrderPayments bounds the newest payments compared with an order
// without a date: no charge window limits them, and the search for split
// payments grows with the fourth power of their number.
const maxUndatedOrderPayments = 500

// autoLinkOrder links the order to the payment matching rule. Transactions in
// the order's currency must match exactly (alone or as a split payment); only
// when none does, transactions in another currency are compared with the
// converted total within fxToleranceBasisPoints.
func (s *EmailService) autoLinkOrder(ctx context.Context, userID string, rule matchRule, order *LedgerEmailOrder) (bool, []string, error) {
	if rule.Pattern == nil {
		return false, nil, nil
	}
	payments, err := s.store.ListLedgerOrderPayments(ctx, userID, order.OrderDate, rule.Window)
	if err != nil {
		return false, nil, err
	}
	if order.OrderDate == "" {
		payments = payments[:min(len(payments), maxUndatedOrderPayments)]
	}
	orderCurrency := normalizeCurrency(order.Currency)
	candidates := make([]LedgerTransaction, 0)
	foreign := make([]LedgerTransaction, 0)
	for _, txn := range payments {
		if !rule.Pattern.MatchString(strings.TrimSpace(txn.CounterpartyName + "\n" + txn.Purpose)) {
			continue
		}
		if normalizeCurrency(txn.Currency) == orderCurrency {
			candidates = append(candidates, txn)
		} else {
			foreign = append(foreign, txn)
		}
	}
	link := func(txns ...LedgerTransaction) {
		ids := make([]uuid.UUID, 0, len(txns))
		for _, txn := range txns {
			ids = append(ids, txn.ID)
		}
		order.LinkedTransactionIDs = ids
		order.MatchStatus = LedgerEmailOrderStatusMatched
	}
	target := absMinor(order.TotalMinor)
	exact := make([]LedgerTransaction, 0)
	for _, candidate := range candidates {
		if -candidate.AmountMinor == target {
			exact = append(exact, candidate)
		}
	}
	if len(exact) == 1 {
		link(exact[0])
		return true, nil, nil
	}
	if len(exact) > 1 {
		return false, []string{"multiple exact transaction matches"}, nil
	}
	if combo := findTransactionCombination(candidates, target); len(combo) > 0 {
		link(combo...)
		return true, []string{"linked split payment"}, nil
	}
	converted := s.convertedMatches(ctx, *order, foreign)
	if len(converted) == 1 {
		link(converted[0])
		return true, []string{"linked by converted amount"}, nil
	}
	if len(converted) > 1 {
		return false, []string{"multiple converted transaction matches"}, nil
	}
	return false, nil, nil
}

// convertedMatches returns the transactions whose amount lies within the
// tolerance around the order total converted into their currency.
func (s *EmailService) convertedMatches(ctx context.Context, order LedgerEmailOrder, txns []LedgerTransaction) []LedgerTransaction {
	targets := map[string]int64{} // 0: no rate
	var matches []LedgerTransaction
	for _, txn := range txns {
		currency := normalizeCurrency(txn.Currency)
		target, known := targets[currency]
		if !known {
			if conversion, ok := s.convertOrderTotal(ctx, order, currency); ok {
				target = conversion.TotalMinor
			}
			targets[currency] = target
		}
		if withinFXTolerance(-txn.AmountMinor, target) {
			matches = append(matches, txn)
		}
	}
	return matches
}

func findTransactionCombination(candidates []LedgerTransaction, target int64) []LedgerTransaction {
	ordered := append([]LedgerTransaction(nil), candidates...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].BookingDate > ordered[j].BookingDate
	})
	var best []LedgerTransaction
	var walk func(start int, sum int64, picked []LedgerTransaction)
	walk = func(start int, sum int64, picked []LedgerTransaction) {
		if best != nil {
			return
		}
		if sum == target && len(picked) > 1 {
			best = append([]LedgerTransaction(nil), picked...)
			return
		}
		if sum > target || len(picked) >= 4 {
			return
		}
		for i := start; i < len(ordered); i++ {
			amount := -ordered[i].AmountMinor
			if amount <= 0 {
				continue
			}
			walk(i+1, sum+amount, append(picked, ordered[i]))
		}
	}
	walk(0, 0, nil)
	return best
}
