package ledger

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/llm"
)

// operationEmailDraft labels the classifier calls of the entry side.
const operationEmailDraft = "ledger.email_draft"

// emailDraftRef is the draft source ref of a message: account and dedup key.
func emailDraftRef(accountID uuid.UUID, key string) string {
	return accountID.String() + ":" + key
}

func parseEmailDraftRef(ref string) (uuid.UUID, string, bool) {
	id, key, ok := strings.Cut(ref, ":")
	accountID, err := uuid.Parse(id)
	if !ok || err != nil || key == "" {
		return uuid.UUID{}, "", false
	}
	return accountID, key, true
}

// entryKnown reports a message whose entry side needs nothing more: its
// draft was decided or is pending.
func (s *EmailService) entryKnown(ctx context.Context, userID string, accountID uuid.UUID, key string) (bool, error) {
	seen, err := s.store.HasLedgerEmailDraftSeen(ctx, userID, accountID, key)
	if err != nil || seen || s.drafts == nil {
		return seen, err
	}
	return s.drafts.HasSource(ctx, userID, drafts.SourceEmail, emailDraftRef(accountID, key))
}

// processEntry runs the classifier on a message and proposes the result in
// the draft inbox. Nothing worth an entry after route both needs no draft
// (the order covers the mail); after route entry it becomes a none draft, so
// the user sees a mail the router thought relevant. A classifier that failed
// on the message always gives a none draft with its note. errTransientLLM
// keeps the entry side open for the next scan.
func (s *EmailService) processEntry(ctx context.Context, run *emailScanRun, w *emailWork, parsed ParsedEmail) error {
	if run.catalog == nil {
		loaded, err := s.classifier.LoadCatalog(ctx, run.userID, run.targets)
		if err != nil {
			return err
		}
		run.catalog = &loaded
	}
	title := truncateRunes(collapseSpaces(parsed.Subject), maxEmailHeaderRunes)
	prop, err := s.classifier.Classify(ctx, operationEmailDraft, *run.catalog,
		extraction.Input{Kind: extraction.InputEmail, Title: title, Text: buildEmailInput(parsed)}, s.now())
	switch {
	case errors.Is(err, llm.ErrDisabled):
		return ErrEmailLLMDisabled
	case err != nil && ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		class := "request"
		if extraction.IsTimeout(err) {
			class = "timeout"
			warn(run.result, w.Label, "LLM request timed out")
		} else {
			warn(run.result, w.Label, "LLM request failed")
		}
		s.logger.Warn("email classification failed", "message", w.Label, "class", class)
		run.result.skip(w.Mailbox)
		return errTransientLLM
	}
	if !(w.route == emailRouteBoth && nothingWorthAnEntry(prop)) {
		created, err := s.createEmailDraft(ctx, run, w, parsed, title, prop)
		if err != nil || !created {
			return err
		}
	}
	return s.store.CloseLedgerEmailSides(ctx, run.userID, run.account.ID, w.processed(), emailSides{Entry: true})
}

// createEmailDraft stores the message data the accept hook needs and the
// draft. false: the draft could not be stored and the entry side stays open.
func (s *EmailService) createEmailDraft(ctx context.Context, run *emailScanRun, w *emailWork, parsed ParsedEmail, title string, prop extraction.Proposal) (bool, error) {
	from := truncateRunes(collapseSpaces(parsed.From), maxEmailHeaderRunes)
	if title == "" {
		title = from
	}
	msg := ledgerEmailDraftMessage{Subject: truncateRunes(collapseSpaces(parsed.Subject), maxEmailHeaderRunes), From: from, Upload: w.Mailbox == nil}
	// a hashed dedup key means the Message-ID is missing or unusable in a link
	if id := strings.TrimSpace(parsed.MessageID); id != "" && id == w.Key {
		msg.MessageID = id
	}
	if !parsed.Date.IsZero() {
		msg.Date = &parsed.Date
	}
	if w.Mailbox != nil {
		msg.emailMailboxRef = *w.Mailbox
	}
	accountID := run.account.ID
	if err := s.store.putLedgerEmailDraftMessage(ctx, run.userID, accountID, w.Key, msg); err != nil {
		return false, err
	}
	source := drafts.Source{Kind: drafts.SourceEmail, Ref: emailDraftRef(accountID, w.Key), Title: title}
	d, err := drafts.New(source, prop.Target, prop.ParentID, prop.Input, prop.Note)
	if err == nil {
		err = s.drafts.Create(ctx, run.userID, d)
	}
	switch {
	case errors.Is(err, drafts.ErrDuplicateSource):
		return true, nil
	case err != nil:
		s.logger.Error("storing email draft", "userID", run.userID, "accountID", accountID, "message", w.Label, "error", err)
		warn(run.result, w.Label, "the draft could not be stored")
		run.result.skip(w.Mailbox)
		return false, s.store.deleteLedgerEmailDraftMessage(run.userID, accountID, w.Key)
	}
	run.result.DraftsCreated++
	return true, nil
}

// nothingWorthAnEntry reports a proposal of a classifier that understood the
// message and found nothing, as opposed to one that failed on it.
func nothingWorthAnEntry(prop extraction.Proposal) bool {
	return prop.Target == drafts.TargetNone && (prop.Note == extraction.NoteUnclassified || prop.Note == extraction.NoteEmptyContent)
}
