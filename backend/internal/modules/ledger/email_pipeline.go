package ledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

const (
	maxFetchedMessages        = 250
	maxConsecutiveLLMFailures = 3
)

var errTransientLLM = errors.New("transient LLM failure")

// emailMessage is one candidate message of a scan, from an upload or IMAP.
type emailMessage struct {
	Label  string                      // "uid 42" or the file name; only used in warnings and logs
	Key    string                      // emailDedupKey
	Header ParsedEmail                 // MessageID, From, Subject, Date only
	Load   func() (ParsedEmail, error) // full message, called only when extraction is needed
	// Mailbox is where the scan saw the message; nil for an upload.
	Mailbox *emailMailboxRef
}

func (m emailMessage) processed() emailProcessed {
	return emailProcessed{Key: m.Key, Mailbox: m.Mailbox}
}

func newScanResult() LedgerEmailScanResult {
	return LedgerEmailScanResult{Warnings: []string{}, Orders: []LedgerEmailOrder{}}
}

// warn adds a per-message warning. The reason comes from a closed set of fixed
// texts so no email data ends up in a warning.
func warn(result *LedgerEmailScanResult, label, reason string) {
	result.Warnings = append(result.Warnings, label+": "+reason)
}

// maxMessageIDBytes bounds the Message-ID part of a storage key: the header is
// sender-controlled and Badger rejects keys above 65000 bytes.
const maxMessageIDBytes = 200

// emailDedupKey identifies a message across scans and sources. It does not
// depend on model output: the Message-ID (verbatim when short and printable,
// else its hash), or a hash of the normalised header block when there is none.
func emailDedupKey(messageID string, header []byte) string {
	id := strings.TrimSpace(messageID)
	switch {
	case id == "":
		normalised := strings.TrimSpace(strings.ReplaceAll(string(header), "\r\n", "\n"))
		sum := sha256.Sum256([]byte(normalised))
		return "nomid:" + hex.EncodeToString(sum[:16])
	case len(id) > maxMessageIDBytes || strings.ContainsFunc(id, unicode.IsControl):
		sum := sha256.Sum256([]byte(id))
		return "mid:" + hex.EncodeToString(sum[:16])
	}
	return id
}

// emailScanRun is the state of one pass over the candidate messages.
type emailScanRun struct {
	userID  string
	account LedgerEmailAccount
	result  *LedgerEmailScanResult
	// targets are the enabled modules the classifier may propose; without
	// any the entry side does not run.
	targets  []string
	catalog  *extraction.Catalog
	failures int
	// rejected counts the order requests the LLM server refused.
	rejected int
}

// warnRejected puts one warning for all rejected requests in front of the
// others: with a wrong configuration there is one per message.
func (r *emailScanRun) warnRejected() {
	if r.rejected > 0 {
		r.result.Warnings = slices.Insert(r.result.Warnings, 0, fmt.Sprintf("%d LLM requests were rejected; check the LLM configuration", r.rejected))
	}
}

// transient counts a transient LLM failure and reports whether the scan
// should stop after it.
func (r *emailScanRun) transient() bool {
	r.failures++
	if r.failures < maxConsecutiveLLMFailures {
		return false
	}
	r.result.Partial = true
	r.result.Warnings = append(r.result.Warnings, "scan stopped after repeated LLM failures")
	return true
}

// emailWork is a message with the sides still to run.
type emailWork struct {
	emailMessage
	route string
	open  emailSides
	// entryKnown: the entry side is done already (decided or pending draft)
	entryKnown bool
}

// processMessages is the one path of scans and uploads: known messages are
// dropped before any LLM call, messages with an open side rerun only that
// side, and the rest goes through the router in batches before the order
// extraction and the classifier run as routed.
func (s *EmailService) processMessages(ctx context.Context, userID string, account LedgerEmailAccount, msgs []emailMessage, result *LedgerEmailScanResult) error {
	run := &emailScanRun{userID: userID, account: account, result: result}
	defer run.warnRejected()
	if s.classifier != nil && s.drafts != nil {
		targets, err := s.classifier.EnabledTargets(ctx, userID)
		if err != nil {
			return err
		}
		run.targets = targets
	}
	reruns, fresh, err := s.planMessages(ctx, run, msgs)
	if err != nil {
		return err
	}
	s.publishScan(account.ID, result)
	for _, w := range reruns {
		if stop, err := s.runMessage(ctx, run, w); stop || err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(fresh, emailRouteBatchSize) {
		if ctx.Err() != nil {
			result.Partial = true
			return ctx.Err()
		}
		err := s.route(ctx, run, batch)
		s.publishScan(account.ID, result)
		switch {
		case errors.Is(err, errTransientLLM):
			if run.transient() {
				return nil
			}
			continue
		case err != nil:
			return s.interrupted(ctx, result, err)
		}
		run.failures = 0
		for _, w := range batch {
			if !w.open.any() {
				continue
			}
			if stop, err := s.runMessage(ctx, run, w); stop || err != nil {
				return err
			}
		}
	}
	return nil
}

// runMessage processes one message; stop ends the scan without an error
// after repeated transient LLM failures.
func (s *EmailService) runMessage(ctx context.Context, run *emailScanRun, w *emailWork) (bool, error) {
	if ctx.Err() != nil {
		run.result.Partial = true
		return true, ctx.Err()
	}
	err := s.processMessage(ctx, run, w)
	s.publishScan(run.account.ID, run.result)
	switch {
	case errors.Is(err, errTransientLLM):
		return run.transient(), nil
	case err != nil:
		return true, s.interrupted(ctx, run.result, err)
	}
	run.failures = 0
	return false, nil
}

// interrupted marks the result partial when the scan context ended.
func (s *EmailService) interrupted(ctx context.Context, result *LedgerEmailScanResult, err error) error {
	if ctx.Err() != nil {
		result.Partial = true
	}
	return err
}

// planMessages sorts the candidates (repeated keys within the batch are
// dropped): a message with an open side is rerun, one the router has not
// seen is fresh, everything else is done. Existing orders count as found.
func (s *EmailService) planMessages(ctx context.Context, run *emailScanRun, msgs []emailMessage) (reruns, fresh []*emailWork, err error) {
	userID, accountID := run.userID, run.account.ID
	queued := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if queued[m.Key] {
			continue
		}
		queued[m.Key] = true
		orderKnown := false
		existing, err := s.store.GetLedgerEmailOrderByMessageID(ctx, userID, m.Key)
		switch {
		case err == nil:
			orderKnown = true
			run.result.OrdersFound++
			run.result.Orders = append(run.result.Orders, existing)
		case !errors.Is(err, storage.ErrNotFound):
			return nil, nil, err
		}
		if !orderKnown {
			if orderKnown, err = s.store.HasLedgerEmailSeen(ctx, userID, accountID, m.Key); err != nil {
				return nil, nil, err
			}
		}
		route, routed, err := s.store.GetLedgerEmailRoute(ctx, userID, accountID, m.Key)
		if err != nil {
			return nil, nil, err
		}
		if orderKnown && !routed {
			continue
		}
		entryKnown, err := s.entryKnown(ctx, userID, accountID, m.Key)
		if err != nil {
			return nil, nil, err
		}
		w := &emailWork{emailMessage: m, entryKnown: entryKnown}
		if !routed {
			fresh = append(fresh, w)
			continue
		}
		w.route, w.open = route.Route, route.Open
		var done emailSides
		if w.open.Order && orderKnown {
			done.Order, w.open.Order = true, false
		}
		if w.open.Entry && (entryKnown || len(run.targets) == 0) {
			done.Entry, w.open.Entry = true, false
		}
		if done.any() {
			if err := s.store.CloseLedgerEmailSides(ctx, userID, accountID, m.processed(), done); err != nil {
				return nil, nil, err
			}
		}
		if w.open.any() {
			reruns = append(reruns, w)
		}
	}
	return reruns, fresh, nil
}

// route asks the router for the batch and stores the verdicts. A message
// whose entry side is known or cannot run loses it: both becomes order,
// entry becomes none. RoutedOut counts only what the router itself sent to
// none.
func (s *EmailService) route(ctx context.Context, run *emailScanRun, batch []*emailWork) error {
	msgs := make([]emailMessage, len(batch))
	for i, w := range batch {
		msgs[i] = w.emailMessage
	}
	routes, err := s.routeBatch(ctx, msgs)
	switch {
	case err == nil:
	case errors.Is(err, llm.ErrDisabled):
		return ErrEmailLLMDisabled
	case ctx.Err() != nil:
		return ctx.Err()
	case isTransientLLMError(err):
		run.result.Warnings = append(run.result.Warnings, "routing request failed; batch retried on the next scan")
		for _, w := range batch {
			run.result.skip(w.Mailbox)
		}
		s.logger.Warn("email routing failed", "class", "request")
		return errTransientLLM
	default:
		// fail open: a wrong route loses a result, extracting all does not
		if isUnusableLLMOutput(err) {
			run.result.Warnings = append(run.result.Warnings, "routing failed; every step runs for the messages of this batch")
			s.logger.Warn("email routing failed", "class", "unusable")
		} else {
			run.result.Warnings = append(run.result.Warnings, "routing request was rejected; extracting all messages of this batch")
			s.logger.Warn("email routing failed", "class", "rejected")
		}
		routes = make([]string, len(batch))
		for i := range routes {
			routes[i] = emailRouteBoth
		}
	}
	records := make([]emailRouted, len(batch))
	for i, w := range batch {
		route := routes[i]
		if route == emailRouteNone {
			run.result.RoutedOut++
		}
		if w.entryKnown || len(run.targets) == 0 {
			route = withoutEntry(route)
		}
		w.route, w.open = route, sidesOf(route)
		records[i] = emailRouted{emailProcessed: w.processed(), Route: route}
	}
	return s.store.RecordLedgerEmailRoutes(ctx, run.userID, run.account.ID, records)
}

// processMessage runs the open sides of one message; the body is loaded once
// for both. It returns errTransientLLM for transient LLM failures, any other
// error is fatal for the scan.
func (s *EmailService) processMessage(ctx context.Context, run *emailScanRun, w *emailWork) error {
	userID, account, result := run.userID, run.account, run.result
	// Skipped counts messages: one whose sides both fail is still one
	skipped := result.Skipped
	defer func() { result.Skipped = min(result.Skipped, skipped+1) }()
	parsed, err := w.Load()
	switch {
	case errors.Is(err, errMessageTooLarge):
		warn(result, w.Label, "message is too large")
		return s.store.MarkLedgerEmailsSeen(ctx, userID, account.ID, EmailSeenTooLarge, w.Key)
	case errors.Is(err, errIMAPRejected):
		return s.handleUnreadable(ctx, userID, account.ID, w.emailMessage, "could not read message", result)
	case errors.Is(err, errMessageParse):
		return s.handleFailedExtraction(ctx, run, w.emailMessage, EmailSeenUnreadable, "could not parse message")
	case err != nil:
		// An I/O error leaves the IMAP connection unusable.
		return imapError(err)
	}
	if w.open.Order {
		if err := s.processOrder(ctx, run, w.emailMessage, parsed); err != nil {
			return err
		}
	}
	if w.open.Entry {
		return s.processEntry(ctx, run, w, parsed)
	}
	return nil
}

// processOrder is the order side of a loaded message.
func (s *EmailService) processOrder(ctx context.Context, run *emailScanRun, m emailMessage, parsed ParsedEmail) error {
	userID, account, result := run.userID, run.account, run.result
	ext, err := s.extractOrder(ctx, parsed)
	switch {
	case errors.Is(err, llm.ErrDisabled):
		return ErrEmailLLMDisabled
	case err != nil && ctx.Err() != nil:
		return ctx.Err()
	case err != nil && isTransientLLMError(err):
		class := "request"
		if errors.Is(err, context.DeadlineExceeded) {
			class = "timeout"
			warn(result, m.Label, "LLM request timed out")
		} else {
			warn(result, m.Label, "LLM request failed")
		}
		s.logger.Warn("email extraction failed", "message", m.Label, "class", class)
		result.skip(m.Mailbox)
		return errTransientLLM
	case err != nil && isUnusableLLMOutput(err):
		s.logger.Warn("email extraction failed", "message", m.Label, "class", "unusable")
		return s.handleFailedExtraction(ctx, run, m, EmailSeenUnusable, "LLM output was unusable")
	case err != nil:
		// not counted against the message: a wrong model name rejects every
		// request, and the messages must still be there once it is fixed
		warn(result, m.Label, "LLM request was rejected")
		s.logger.Warn("email extraction failed", "message", m.Label, "class", "rejected")
		result.skip(m.Mailbox)
		run.rejected++
		return nil
	}
	if !ext.IsOrder {
		return s.store.MarkLedgerEmailsProcessed(ctx, userID, account.ID, EmailSeenNotOrder, m.processed())
	}
	extracted, err := validateExtraction(ext, parsed.Date)
	if err != nil {
		s.logger.Warn("email extraction failed", "message", m.Label, "class", "incomplete")
		return s.handleFailedExtraction(ctx, run, m, EmailSeenUnusable, "extraction result was incomplete")
	}
	return s.storeOrder(ctx, userID, m, newScannedOrder(account.ID, m, parsed.Subject, extracted), result)
}

// newScannedOrder is the unmatched order extracted from a message.
func newScannedOrder(accountID uuid.UUID, m emailMessage, subject string, e extractedOrder) LedgerEmailOrder {
	now := time.Now().UTC()
	return LedgerEmailOrder{
		ID:              uuid.New(),
		EmailAccountID:  accountID,
		ImporterID:      LedgerEmailImporterLLM,
		Merchant:        e.Merchant,
		PaymentMethod:   e.PaymentMethod,
		ExternalOrderID: e.ExternalOrderID,
		OrderDate:       e.OrderDate,
		TotalMinor:      e.TotalMinor,
		Currency:        e.Currency,
		Items:           e.Items,
		EmailMessageID:  m.Key,
		EmailSubject:    subject,
		MatchStatus:     LedgerEmailOrderStatusUnmatched,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
}

func (s *EmailService) storeOrder(ctx context.Context, userID string, m emailMessage, order LedgerEmailOrder, result *LedgerEmailScanResult) error {
	linked, linkWarnings, err := s.autoLinkOrder(ctx, userID, matchRuleForOrder(order), &order)
	if err != nil {
		return err
	}
	for _, w := range linkWarnings {
		warn(result, m.Label, w)
	}
	if err := s.store.CreateScannedLedgerEmailOrder(ctx, userID, order, m.Mailbox); err != nil {
		if errors.Is(err, storage.ErrConflict) && !errors.Is(err, storage.ErrRetriesExhausted) {
			return s.useExistingOrder(ctx, userID, order.EmailAccountID, m, result)
		}
		return err
	}
	if linked {
		if _, err := s.store.LinkLedgerEmailOrder(ctx, userID, order.ID, LedgerEmailOrderLinkInput{TransactionIDs: order.LinkedTransactionIDs}); err != nil {
			return err
		}
		result.OrdersLinked++
	}
	stored, err := s.store.GetLedgerEmailOrder(ctx, userID, order.ID)
	if err != nil {
		return err
	}
	result.OrdersFound++
	result.OrdersNew++
	result.Orders = append(result.Orders, stored)
	return nil
}

// maxFetchRejections is how often the server may refuse to deliver the same
// message, or its headers may be unreadable, before it is ignored. Until then
// a failure makes the scan incomplete; afterwards a permanently unreadable
// message (corrupt, no permission) cannot keep every scan incomplete.
const maxFetchRejections = 3

func (s *EmailService) handleUnreadable(ctx context.Context, userID string, accountID uuid.UUID, m emailMessage, reason string, result *LedgerEmailScanResult) error {
	count, err := s.store.RecordLedgerEmailRejection(ctx, userID, accountID, m.Key)
	if err != nil {
		return err
	}
	if count >= maxFetchRejections {
		warn(result, m.Label, "message could not be read repeatedly and is ignored from now on")
		return s.store.MarkLedgerEmailsSeen(ctx, userID, accountID, EmailSeenUnreadable, m.Key)
	}
	warn(result, m.Label, reason)
	result.skip(m.Mailbox)
	return nil
}

// defaultMaxExtractionFailures is how often the model may give no usable
// answer for the same message, or its body may be unparseable, before it is
// ignored.
const defaultMaxExtractionFailures = 3

// handleFailedExtraction counts a message that cannot be parsed or whose
// answer is unusable. Below the limit it is skipped, so the next scan retries
// it; at the limit it gets the marker and no longer holds the scan anchor.
func (s *EmailService) handleFailedExtraction(ctx context.Context, run *emailScanRun, m emailMessage, marker, reason string) error {
	count, err := s.store.RecordLedgerEmailExtractionFailure(ctx, run.userID, run.account.ID, m.Key)
	if err != nil {
		return err
	}
	if count >= s.maxExtractionFailures {
		warn(run.result, m.Label, "message could not be extracted repeatedly and is ignored from now on")
		return s.store.MarkLedgerEmailsSeen(ctx, run.userID, run.account.ID, marker, m.Key)
	}
	warn(run.result, m.Label, reason)
	run.result.skip(m.Mailbox)
	return nil
}

// useExistingOrder handles a message that another scan stored in the
// meantime: its order side is done.
func (s *EmailService) useExistingOrder(ctx context.Context, userID string, accountID uuid.UUID, m emailMessage, result *LedgerEmailScanResult) error {
	existing, err := s.store.GetLedgerEmailOrderByMessageID(ctx, userID, m.Key)
	if err != nil {
		return err
	}
	if err := s.store.CloseLedgerEmailSides(ctx, userID, accountID, m.processed(), emailSides{Order: true}); err != nil {
		return err
	}
	result.OrdersFound++
	result.Orders = append(result.Orders, existing)
	return nil
}

// isTransientLLMError separates failures that say nothing about the message
// (timeouts, network, rate limits, server and auth errors) from answers that
// are unusable for this message. Callers check the scan context first.
func isTransientLLMError(err error) bool {
	if isUnusableLLMOutput(err) {
		return false
	}
	if apiErr, ok := errors.AsType[*llm.APIError](err); ok {
		switch status := apiErr.StatusCode; {
		case status == 408, status == 429, status == 401, status == 403, status >= 500:
			return true
		default:
			return false
		}
	}
	return true
}

// isUnusableLLMOutput reports a model answer that cannot be used for this
// message. Only these count towards the per-message failure limit: a rejected
// request (4xx) may be a configuration error that says nothing about the message.
func isUnusableLLMOutput(err error) bool {
	return errors.Is(err, llm.ErrInvalidOutput) || errors.Is(err, llm.ErrRefused) || errors.Is(err, llm.ErrTruncated)
}
