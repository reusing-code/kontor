package ledger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/reusing-code/kontor/backend/internal/drafts"
)

// EmailDraftHooks link the source email when an email draft is accepted and
// mark it so it is not proposed again when the draft is decided. The mailbox
// is only changed when the account has an action for processed messages,
// once every result of the message is final, in the background.
type EmailDraftHooks struct {
	store  *Store
	logger *slog.Logger
	// actions carries out the account's action for processed messages in the
	// background; the hooks themselves never wait for the mail server.
	actions *emailActions
}

var _ drafts.SourceHooks = EmailDraftHooks{}

const emailDraftNotLinkedWarning = "the email could not be linked: its account or message data no longer exists"

func (h EmailDraftHooks) OnAccept(ctx context.Context, userID string, d drafts.Draft, in drafts.AcceptInput) ([]string, error) {
	accountID, key, ok := parseEmailDraftRef(d.Source.Ref)
	if !ok {
		return nil, errors.New("invalid email draft ref")
	}
	if !ValidEmailLinkEntityType(in.EntityType) {
		// the user changed the draft to a type emails are not linked to
		if err := h.store.DecideLedgerEmailDraft(ctx, userID, accountID, key, EmailDraftSeenAccepted); err != nil {
			return nil, err
		}
		h.actions.Kick(userID, accountID)
		return []string{}, nil
	}
	res, err := h.store.AcceptLedgerEmailDraft(ctx, userID, accountID, key, in.EntityType, in.EntityID)
	if err != nil {
		return nil, err
	}
	h.actions.Kick(userID, accountID)
	warnings := []string{}
	switch {
	case res.EntityMissing:
		warnings = append(warnings, "the entity was not found, so the email and the transactions of its order were not linked to it")
	case !res.Linked:
		warnings = append(warnings, emailDraftNotLinkedWarning)
	}
	if res.MissingTransactions > 0 {
		warnings = append(warnings, fmt.Sprintf("%d transaction(s) of the email's order no longer exist and were not linked", res.MissingTransactions))
	}
	return warnings, nil
}

func (h EmailDraftHooks) OnReject(ctx context.Context, userID string, d drafts.Draft) []string {
	accountID, key, ok := parseEmailDraftRef(d.Source.Ref)
	if !ok {
		return []string{"invalid email draft ref"}
	}
	if err := h.store.DecideLedgerEmailDraft(ctx, userID, accountID, key, EmailDraftSeenRejected); err != nil {
		h.logger.Warn("marking rejected email draft", "draftId", d.ID, "error", err)
		return []string{"the email could not be marked and may be proposed again"}
	}
	h.actions.Kick(userID, accountID)
	return []string{}
}
