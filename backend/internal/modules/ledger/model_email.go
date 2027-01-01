package ledger

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	LedgerEmailOrderStatusUnmatched = "unmatched"
	LedgerEmailOrderStatusMatched   = "matched"
	LedgerEmailOrderStatusRejected  = "rejected"

	// Legacy importer IDs of orders stored before the LLM extraction.
	LedgerEmailImporterAmazonDE = "amazon.de"
	LedgerEmailImporterPayPalDE = "paypal.de"
	LedgerEmailImporterLLM      = "llm"

	PaymentMethodPayPal       = "paypal"
	PaymentMethodCard         = "card"
	PaymentMethodDirectDebit  = "direct_debit"
	PaymentMethodBankTransfer = "bank_transfer"
	PaymentMethodOther        = "other"
	PaymentMethodUnknown      = "unknown"
)

const (
	EmailSeenNotOrder = "not_order"
	// EmailSeenPreClass is the marker of the former pre-classification; it
	// stays valid for messages marked before the router replaced it.
	EmailSeenPreClass   = "preclass"
	EmailSeenRoutedOut  = "routed_out"
	EmailSeenTooLarge   = "too_large"
	EmailSeenUnreadable = "unreadable"
	EmailSeenUnusable   = "unusable"
)

// ledgerEmailSeen marks a message that was processed without producing an
// order, so later scans skip it.
type ledgerEmailSeen struct {
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

var paymentMethods = []string{
	PaymentMethodPayPal,
	PaymentMethodCard,
	PaymentMethodDirectDebit,
	PaymentMethodBankTransfer,
	PaymentMethodOther,
	PaymentMethodUnknown,
}

type LedgerEmailAccount struct {
	ID                uuid.UUID `json:"id"`
	Name              string    `json:"name"`
	IMAPHost          string    `json:"imapHost"`
	IMAPPort          int       `json:"imapPort"`
	Username          string    `json:"username"`
	EncryptedPassword string    `json:"-"`
	// Security is how the connection is encrypted; an empty value is
	// EmailSecurityTLS.
	Security EmailSecurity `json:"security"`
	Folder   string        `json:"folder"`
	// ProcessedAction is what happens in the mailbox to a message of Folder
	// once every result of it is final (EmailActionKeep when empty);
	// ProcessedFolder is the target of EmailActionMove.
	ProcessedAction       string     `json:"processedAction,omitempty"`
	ProcessedFolder       string     `json:"processedFolder,omitempty"`
	ScanSince             string     `json:"scanSince"`
	LastScanAt            *time.Time `json:"lastScanAt,omitempty"`
	LastScanAttemptAt     *time.Time `json:"lastScanAttemptAt,omitempty"`
	LastScanStatusMessage string     `json:"lastScanStatusMessage,omitempty"`
	// ScanResumePending marks a partial scan that the scheduler continues
	// after emailScanResumeDelay instead of the full interval.
	ScanResumePending bool `json:"scanResumePending,omitempty"`
	// ScanCursor is where the next scan continues while a listing of more
	// than maxFetchedMessages is worked off; internal to the scans.
	ScanCursor *emailScanCursor `json:"-"`
	// ScanAnchor is the message up to which everything in the folder is dealt
	// with; internal to the scans.
	ScanAnchor *emailScanAnchor `json:"-"`
	CreatedAt  time.Time        `json:"createdAt"`
	UpdatedAt  time.Time        `json:"updatedAt"`
}

// ledgerEmailAccountView is the account as the API returns it.
type ledgerEmailAccountView struct {
	LedgerEmailAccount
	// MailboxActionsGivenUp counts the processed messages the mail server
	// refused to move or delete until Kontor stopped trying.
	MailboxActionsGivenUp int `json:"mailboxActionsGivenUp"`
}

// emailScanAnchor is the message below and including which the scans never
// look again. A message put into the folder gets a higher UID than all before
// it, however old it is. UIDs only mean something together with the
// UIDVALIDITY.
type emailScanAnchor struct {
	UIDValidity uint32 `json:"uidValidity"`
	UID         uint32 `json:"uid"`
}

// emailScanCursor is the last message of the pages already listed since the
// anchor.
type emailScanCursor struct {
	UIDValidity uint32 `json:"uidValidity"`
	UID         uint32 `json:"uid"`
	// Hold is the lowest UID those pages left to retry, 0 for none: the end of
	// the listing must not move the anchor past it.
	Hold uint32 `json:"hold,omitempty"`
}

// needsRescan reports whether a scan state gained with a says nothing about
// b: another folder or mailbox, or an earlier start date. The
// security mode only changes how the server is reached.
func (a LedgerEmailAccount) needsRescan(b LedgerEmailAccount) bool {
	return a.IMAPHost != b.IMAPHost || a.IMAPPort != b.IMAPPort || a.Username != b.Username || a.Folder != b.Folder ||
		b.ScanSince < a.ScanSince
}

// makeDue lets the next scheduler tick scan the account.
func (a *LedgerEmailAccount) makeDue() {
	a.LastScanAttemptAt = nil
	a.ScanResumePending = false
}

// resetScanAnchor makes the next scan list the whole folder since ScanSince.
func (a *LedgerEmailAccount) resetScanAnchor() {
	a.LastScanAt = nil
	a.ScanAnchor = nil
	a.ScanCursor = nil
	a.makeDue()
}

// storableLedgerEmailAccount includes EncryptedPassword for persistence
// (LedgerEmailAccount has json:"-" on it so it never leaves the API).
type storableLedgerEmailAccount struct {
	ID                    uuid.UUID     `json:"id"`
	Name                  string        `json:"name"`
	IMAPHost              string        `json:"imapHost"`
	IMAPPort              int           `json:"imapPort"`
	Username              string        `json:"username"`
	EncryptedPassword     string        `json:"encryptedPassword"`
	Security              EmailSecurity `json:"security,omitempty"`
	Folder                string        `json:"folder"`
	ProcessedAction       string        `json:"processedAction,omitempty"`
	ProcessedFolder       string        `json:"processedFolder,omitempty"`
	ScanSince             string        `json:"scanSince"`
	LastScanAt            *time.Time    `json:"lastScanAt,omitempty"`
	LastScanAttemptAt     *time.Time    `json:"lastScanAttemptAt,omitempty"`
	LastScanStatusMessage string        `json:"lastScanStatusMessage,omitempty"`
	ScanResumePending     bool          `json:"scanResumePending,omitempty"`

	ScanCursor *emailScanCursor `json:"scanCursor,omitempty"`
	ScanAnchor *emailScanAnchor `json:"scanAnchor,omitempty"`
	CreatedAt  time.Time        `json:"createdAt"`
	UpdatedAt  time.Time        `json:"updatedAt"`
}

// storedLedgerEmailAccount reads a stored account: records written before
// the security mode have only useTls.
type storedLedgerEmailAccount struct {
	storableLedgerEmailAccount
	UseTLS bool `json:"useTls"`
}

func (s storedLedgerEmailAccount) account() LedgerEmailAccount {
	a := LedgerEmailAccount(s.storableLedgerEmailAccount)
	if a.Security == "" {
		a.Security = legacyEmailSecurity(s.UseTLS)
	}
	return a
}

// storableEmailAccount is what is written: only security, an empty one as
// EmailSecurityTLS.
func storableEmailAccount(a LedgerEmailAccount) storableLedgerEmailAccount {
	if a.Security == "" {
		a.Security = EmailSecurityTLS
	}
	return storableLedgerEmailAccount(a)
}

// LedgerEmailScanState is the outcome of a scan as recorded on the account.
// CompletedAt is shown as the last scan (LastScanAt) and must only be set for
// complete IMAP scans; AttemptedAt schedules the next background scan, after
// emailScanResumeDelay when Resume is set and after the interval otherwise.
type LedgerEmailScanState struct {
	Status      string
	AttemptedAt *time.Time
	CompletedAt *time.Time
	Resume      bool
	// Scanned is the account as the mailbox scan started with it, nil when
	// no mailbox was scanned. When the account needs a rescan by now, only
	// Status is stored. Cursor and Anchor replace the account's (nil clears).
	Scanned *LedgerEmailAccount
	Cursor  *emailScanCursor
	Anchor  *emailScanAnchor
}

type LedgerEmailAccountInput struct {
	Name     string        `json:"name"`
	IMAPHost string        `json:"imapHost"`
	IMAPPort int           `json:"imapPort"`
	Username string        `json:"username"`
	Password string        `json:"password,omitempty"`
	Security EmailSecurity `json:"security"`
	Folder   string        `json:"folder"`
	EmailProcessedActions
	ScanSince string `json:"scanSince"`
}

// LedgerEmailFoldersInput holds the connection as entered in the account
// dialog. Without a password the stored one of AccountID is used.
type LedgerEmailFoldersInput struct {
	AccountID *uuid.UUID    `json:"accountId,omitempty"`
	IMAPHost  string        `json:"imapHost"`
	IMAPPort  int           `json:"imapPort"`
	Username  string        `json:"username"`
	Password  string        `json:"password,omitempty"`
	Security  EmailSecurity `json:"security"`
}

func (a *LedgerEmailFoldersInput) Validate() error {
	a.IMAPHost = strings.TrimSpace(a.IMAPHost)
	a.Username = strings.TrimSpace(a.Username)
	a.Password = strings.TrimSpace(a.Password)
	if a.IMAPHost == "" {
		return errors.New("imapHost is required")
	}
	if a.Username == "" {
		return errors.New("username is required")
	}
	return validateIMAPConnection(a.IMAPHost, &a.IMAPPort, &a.Security, a.Username, a.Password)
}

// EmailSecurity says how an IMAP connection is encrypted.
type EmailSecurity string

const (
	// EmailSecurityTLS is implicit TLS from the first byte (port 993).
	EmailSecurityTLS EmailSecurity = "tls"
	// EmailSecurityStartTLS upgrades a plain connection with STARTTLS
	// before the login (port 143); there is no fallback to clear text.
	EmailSecurityStartTLS EmailSecurity = "starttls"
	// EmailSecurityNone sends everything, the password included, in clear
	// text. Only on explicit choice.
	EmailSecurityNone EmailSecurity = "none"
)

var errEmailSecurityInvalid = errors.New("security must be tls, starttls or none")

// normalizeEmailSecurity checks a mode; an empty one is EmailSecurityTLS.
func normalizeEmailSecurity(security EmailSecurity) (EmailSecurity, error) {
	switch security = EmailSecurity(strings.TrimSpace(string(security))); security {
	case "":
		return EmailSecurityTLS, nil
	case EmailSecurityTLS, EmailSecurityStartTLS, EmailSecurityNone:
		return security, nil
	default:
		return "", errEmailSecurityInvalid
	}
}

// legacyEmailSecurity maps the useTls flag of records and exports written
// before the security mode.
func legacyEmailSecurity(useTLS bool) EmailSecurity {
	if useTLS {
		return EmailSecurityTLS
	}
	return EmailSecurityNone
}

const (
	defaultIMAPTLSPort   = 993
	defaultIMAPPlainPort = 143
)

// validateIMAPConnection is the one check of IMAP connection settings: the
// security mode must be known (empty means TLS), the port (0 means the
// mode's default) must be a TCP port, and host, username and password go
// into IMAP commands, where a line break would start another command, so
// they must not contain control characters.
func validateIMAPConnection(host string, port *int, security *EmailSecurity, username, password string) error {
	mode, err := normalizeEmailSecurity(*security)
	if err != nil {
		return err
	}
	*security = mode
	if *port == 0 {
		*port = defaultIMAPPlainPort
		if mode == EmailSecurityTLS {
			*port = defaultIMAPTLSPort
		}
	}
	if *port < 1 || *port > 65535 {
		return errors.New("imapPort is invalid")
	}
	for _, value := range []string{host, username, password} {
		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("connection settings must not contain control characters")
		}
	}
	return nil
}

// exportedEmailAccount is an email account of an export section. Exports
// write only security; UseTLS reads the flag of exports written before it,
// DraftsFolder the folder of the former Kontor inbox (the other fields of
// that folder and preClassify are ignored).
type exportedEmailAccount struct {
	LedgerEmailAccount
	UseTLS *bool `json:"useTls,omitempty"`
	// ScanAnchor goes with the account like LastScanAt: the markers of handled
	// messages are not exported, so a restored account that started over would
	// propose all of them again.
	ScanAnchor   *emailScanAnchor `json:"scanAnchor,omitempty"`
	DraftsFolder string           `json:"draftsFolder,omitempty"`
}

// validImportedEmailAccount runs the checks an account gets on create or
// update that an export can fail (exports have no password): the
// connection settings, the folder (empty in old exports) and the processed
// action. It returns the account with its security mode: from useTls for an
// older export, TLS when neither is set. The error names only the setting.
func validImportedEmailAccount(e exportedEmailAccount) (LedgerEmailAccount, error) {
	a := e.LedgerEmailAccount
	if a.Security == "" && e.UseTLS != nil {
		a.Security = legacyEmailSecurity(*e.UseTLS)
	}
	port := a.IMAPPort
	if validateIMAPConnection(a.IMAPHost, &port, &a.Security, a.Username, "") != nil {
		return LedgerEmailAccount{}, errors.New("invalid connection settings")
	}
	for _, folder := range []string{a.Folder, a.ProcessedFolder} {
		if strings.IndexFunc(folder, unicode.IsControl) >= 0 {
			return LedgerEmailAccount{}, errors.New("an invalid folder")
		}
	}
	if strings.TrimSpace(a.Folder) != "" {
		folder, err := normalizeEmailFolder(a.Folder)
		if err != nil {
			return LedgerEmailAccount{}, errors.New("an invalid folder")
		}
		a.Folder = folder
	}
	action, target, err := normalizeEmailProcessedAction(a.ProcessedAction, a.ProcessedFolder, a.Folder)
	if err != nil {
		return LedgerEmailAccount{}, errors.New("an invalid processed action")
	}
	a.ProcessedAction, a.ProcessedFolder = action, target
	a.ScanAnchor = e.ScanAnchor
	return a, nil
}

type LedgerEmailAccountUpdateInput struct {
	Name     string        `json:"name"`
	IMAPHost string        `json:"imapHost"`
	IMAPPort int           `json:"imapPort"`
	Username string        `json:"username"`
	Password *string       `json:"password,omitempty"`
	Security EmailSecurity `json:"security"`
	Folder   string        `json:"folder"`
	EmailProcessedActions
	ScanSince string `json:"scanSince"`
}

type LedgerEmailOrderItem struct {
	Name            string `json:"name"`
	Quantity        int    `json:"quantity"`
	UnitPriceMinor  int64  `json:"unitPriceMinor"`
	TotalPriceMinor int64  `json:"totalPriceMinor"`
}

type LedgerEmailOrderCandidate struct {
	Transaction   LedgerTransaction `json:"transaction"`
	AccountName   string            `json:"accountName"`
	DateDeltaDays *int              `json:"dateDeltaDays,omitempty"`
	// AmountComparable is false when the transaction's currency differs from
	// the order's and no exchange rate was available.
	AmountComparable bool `json:"amountComparable"`
}

// LedgerEmailOrderConversion is the order total in another currency at the
// ECB reference rate published on RateDate.
type LedgerEmailOrderConversion struct {
	Currency   string  `json:"currency"`
	TotalMinor int64   `json:"totalMinor"`
	Rate       float64 `json:"rate"`
	RateDate   string  `json:"rateDate"`
}

type LedgerEmailOrderCandidatesResult struct {
	Items []LedgerEmailOrderCandidate `json:"items"`
	ChargeWindow
	// Conversions holds the order total in each ledger account currency that
	// differs from the order's; UnconvertedCurrencies lists those without a rate.
	Conversions           []LedgerEmailOrderConversion `json:"conversions,omitempty"`
	UnconvertedCurrencies []string                     `json:"unconvertedCurrencies,omitempty"`
}

type LedgerEmailOrder struct {
	ID                   uuid.UUID              `json:"id"`
	EmailAccountID       uuid.UUID              `json:"emailAccountId"`
	ImporterID           string                 `json:"importerId"`
	ExternalOrderID      string                 `json:"externalOrderId,omitempty"`
	OrderDate            string                 `json:"orderDate"`
	TotalMinor           int64                  `json:"totalMinor"`
	Currency             string                 `json:"currency"`
	Merchant             string                 `json:"merchant,omitempty"`
	PaymentMethod        string                 `json:"paymentMethod,omitempty"`
	Items                []LedgerEmailOrderItem `json:"items,omitempty"`
	EmailMessageID       string                 `json:"emailMessageId,omitempty"`
	EmailSubject         string                 `json:"emailSubject,omitempty"`
	MatchStatus          string                 `json:"matchStatus"`
	LinkedTransactionIDs []uuid.UUID            `json:"linkedTransactionIds,omitempty"`
	CreatedAt            time.Time              `json:"createdAt"`
	UpdatedAt            time.Time              `json:"updatedAt"`
}

type LedgerEmailOrderLinkInput struct {
	TransactionIDs []uuid.UUID `json:"transactionIds"`
}

type LedgerEmailScanResult struct {
	EmailsScanned int `json:"emailsScanned"`
	OrdersFound   int `json:"ordersFound"`
	OrdersNew     int `json:"ordersNew"`
	OrdersLinked  int `json:"ordersLinked"`
	// DraftsCreated counts the drafts the entry side proposed in the draft
	// inbox; RoutedOut the messages the router itself sent to none.
	DraftsCreated int                `json:"draftsCreated"`
	RoutedOut     int                `json:"routedOut"`
	Warnings      []string           `json:"warnings,omitempty"`
	Orders        []LedgerEmailOrder `json:"orders,omitempty"`
	Partial       bool               `json:"partial,omitempty"`
	// Skipped counts messages that were left unprocessed for a reason that is
	// worth retrying: a transient LLM or IMAP failure, a rejected request, or
	// a message that could not be read or extracted, below its limit.
	Skipped int `json:"skipped,omitempty"`
	// More: the folder has more matching messages than one scan lists; the
	// next scan continues at cursor.
	More bool `json:"more,omitempty"`
	// skippedEarlier: this scan listed the last page, but an earlier page
	// left a message to retry.
	skippedEarlier bool
	// cursor is where the next scan continues, anchor the message up to which
	// all is dealt with, and hold the lowest UID this scan skipped (0: none).
	cursor *emailScanCursor
	anchor *emailScanAnchor
	hold   uint32
}

// skip counts a message that is left for a later scan; ref is nil for an
// upload.
func (r *LedgerEmailScanResult) skip(ref *emailMailboxRef) {
	r.Skipped++
	if ref != nil {
		r.hold = lowestHold(r.hold, ref.UID)
	}
}

// lowestHold is the lower of two held UIDs, where 0 holds nothing.
func lowestHold(a, b uint32) uint32 {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

// Complete reports whether every matching message was dealt with, by this
// scan and the earlier pages of its listing.
func (r LedgerEmailScanResult) Complete() bool {
	return !r.Partial && r.Skipped == 0 && !r.More && !r.skippedEarlier
}

// finishPage moves the cursor past a page whose messages were all handled or
// counted as skipped. After the last page the round is over: the cursor is
// cleared and the anchor moves to the last message of the round, or to just
// below the lowest skipped one, which the next round lists again.
func (r *LedgerEmailScanResult) finishPage(uidValidity uint32, page []uint32, more bool) {
	var last, earlier uint32
	if r.cursor != nil {
		last, earlier = r.cursor.UID, r.cursor.Hold
	}
	if len(page) > 0 {
		last = page[len(page)-1]
	}
	hold := lowestHold(earlier, r.hold)
	if more {
		r.More = true
		r.cursor = &emailScanCursor{UIDValidity: uidValidity, UID: last, Hold: hold}
		return
	}
	r.skippedEarlier = earlier != 0
	r.cursor = nil
	if hold != 0 {
		last = hold - 1
	}
	// without a UIDVALIDITY the server does not promise stable UIDs
	if last != 0 && uidValidity != 0 {
		r.anchor = &emailScanAnchor{UIDValidity: uidValidity, UID: last}
	}
}

const maxEmailFolderRunes = 255

func normalizeEmailFolder(folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if folder == "" {
		return "", errors.New("folder is required")
	}
	if !utf8.ValidString(folder) || utf8.RuneCountInString(folder) > maxEmailFolderRunes || strings.IndexFunc(folder, unicode.IsControl) >= 0 {
		return "", errors.New("folder is invalid")
	}
	return folder, nil
}

// Actions for processed messages of a folder.
const (
	EmailActionKeep   = "keep"
	EmailActionMove   = "move"
	EmailActionDelete = "delete"
)

// EmailProcessedActions are the account fields that say what happens in the
// mailbox to processed messages.
type EmailProcessedActions struct {
	ProcessedAction string `json:"processedAction"`
	ProcessedFolder string `json:"processedFolder"`
}

// normalize validates the action against the (already normalised) folder. A
// move target must not be the folder itself.
func (p *EmailProcessedActions) normalize(folder string) error {
	var err error
	p.ProcessedAction, p.ProcessedFolder, err = normalizeEmailProcessedAction(p.ProcessedAction, p.ProcessedFolder, folder)
	return err
}

func normalizeEmailProcessedAction(action, target, folder string) (string, string, error) {
	switch action = strings.TrimSpace(action); action {
	case "", EmailActionKeep:
		return EmailActionKeep, "", nil
	case EmailActionDelete:
		return EmailActionDelete, "", nil
	case EmailActionMove:
	default:
		return "", "", errors.New("processedAction is invalid")
	}
	if strings.TrimSpace(target) == "" {
		return "", "", errors.New("processedFolder is required")
	}
	target, err := normalizeEmailFolder(target)
	if err != nil {
		return "", "", errors.New("processedFolder is invalid")
	}
	if target == folder {
		return "", "", errors.New("processedFolder must differ from folder")
	}
	return EmailActionMove, target, nil
}

// apply copies the validated action to the account.
func (p EmailProcessedActions) apply(a *LedgerEmailAccount) {
	a.ProcessedAction, a.ProcessedFolder = p.ProcessedAction, p.ProcessedFolder
}

// emailSourceOrders is the segment of the account's folder in the pending
// action keys (idx/epend/{accountId}/o/{key}).
const emailSourceOrders = "o"

// processedAction returns the action for processed messages and its move
// target.
func (a LedgerEmailAccount) processedAction() (action, target string) {
	action, target = a.ProcessedAction, a.ProcessedFolder
	if action == "" {
		action = EmailActionKeep
	}
	return action, target
}

func (a *LedgerEmailAccountInput) Validate() error {
	a.Name = strings.TrimSpace(a.Name)
	a.IMAPHost = strings.TrimSpace(a.IMAPHost)
	a.Username = strings.TrimSpace(a.Username)
	a.Password = strings.TrimSpace(a.Password)
	a.ScanSince = strings.TrimSpace(a.ScanSince)
	folder, err := normalizeEmailFolder(a.Folder)
	if err != nil {
		return err
	}
	a.Folder = folder
	if err := a.normalize(folder); err != nil {
		return err
	}
	if a.Name == "" {
		return errors.New("name is required")
	}
	if a.IMAPHost == "" {
		return errors.New("imapHost is required")
	}
	if a.Username == "" {
		return errors.New("username is required")
	}
	if a.Password == "" {
		return errors.New("password is required")
	}
	if err := validateIMAPConnection(a.IMAPHost, &a.IMAPPort, &a.Security, a.Username, a.Password); err != nil {
		return err
	}
	if a.ScanSince == "" {
		return errors.New("scanSince is required")
	}
	if _, err := time.Parse("2006-01-02", a.ScanSince); err != nil {
		return ErrLedgerScanSinceInvalid
	}
	return nil
}

func (a *LedgerEmailAccountUpdateInput) Validate() error {
	a.Name = strings.TrimSpace(a.Name)
	a.IMAPHost = strings.TrimSpace(a.IMAPHost)
	a.Username = strings.TrimSpace(a.Username)
	a.ScanSince = strings.TrimSpace(a.ScanSince)
	folder, err := normalizeEmailFolder(a.Folder)
	if err != nil {
		return err
	}
	a.Folder = folder
	if err := a.normalize(folder); err != nil {
		return err
	}
	if a.Password != nil {
		trimmed := strings.TrimSpace(*a.Password)
		a.Password = &trimmed
	}
	if a.Name == "" {
		return errors.New("name is required")
	}
	if a.IMAPHost == "" {
		return errors.New("imapHost is required")
	}
	if a.Username == "" {
		return errors.New("username is required")
	}
	password := ""
	if a.Password != nil {
		password = *a.Password
	}
	if err := validateIMAPConnection(a.IMAPHost, &a.IMAPPort, &a.Security, a.Username, password); err != nil {
		return err
	}
	if a.ScanSince == "" {
		return errors.New("scanSince is required")
	}
	if _, err := time.Parse("2006-01-02", a.ScanSince); err != nil {
		return ErrLedgerScanSinceInvalid
	}
	return nil
}

// Validation errors of email accounts and order links, answered with 400.
var (
	ErrLedgerScanSinceInvalid    = errors.New("scanSince must be in YYYY-MM-DD format")
	ErrLedgerTransactionIDsEmpty = errors.New("transactionIds must contain at least one id")
)

func (i *LedgerEmailOrderLinkInput) Validate() error {
	i.TransactionIDs = NormalizeLinkedTransactionIDs(i.TransactionIDs)
	if len(i.TransactionIDs) == 0 {
		return ErrLedgerTransactionIDsEmpty
	}
	return nil
}

func NormalizeLedgerEmailOrderItems(items []LedgerEmailOrderItem) []LedgerEmailOrderItem {
	if len(items) == 0 {
		return []LedgerEmailOrderItem{}
	}
	normalized := make([]LedgerEmailOrderItem, 0, len(items))
	for _, item := range items {
		item.Name = strings.TrimSpace(item.Name)
		if item.Name == "" {
			continue
		}
		if item.Quantity <= 0 {
			item.Quantity = 1
		}
		normalized = append(normalized, item)
	}
	if normalized == nil {
		return []LedgerEmailOrderItem{}
	}
	return normalized
}

func NormalizeLedgerEmailOrder(order LedgerEmailOrder) LedgerEmailOrder {
	order.Items = NormalizeLedgerEmailOrderItems(order.Items)
	order.LinkedTransactionIDs = NormalizeLinkedTransactionIDs(order.LinkedTransactionIDs)
	if order.Currency == "" {
		order.Currency = "EUR"
	}
	if order.MatchStatus == "" {
		if len(order.LinkedTransactionIDs) > 0 {
			order.MatchStatus = LedgerEmailOrderStatusMatched
		} else {
			order.MatchStatus = LedgerEmailOrderStatusUnmatched
		}
	}
	return order
}
