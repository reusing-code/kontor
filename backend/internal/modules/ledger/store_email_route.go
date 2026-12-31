package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// Routes of a message: which extractors run for it.
const (
	emailRouteOrder = "order"
	emailRouteEntry = "entry"
	emailRouteBoth  = "both"
	emailRouteNone  = "none"
)

// emailSides are the extractors of a message: the order extraction and the
// classifier that proposes an entry in the draft inbox.
type emailSides struct {
	Order bool `json:"order"`
	Entry bool `json:"entry"`
}

func (s emailSides) any() bool { return s.Order || s.Entry }

// sidesOf returns the extractors a route runs.
func sidesOf(route string) emailSides {
	return emailSides{Order: route == emailRouteOrder || route == emailRouteBoth, Entry: route == emailRouteEntry || route == emailRouteBoth}
}

// ledgerEmailRoute is the router's verdict on a message while one of its
// sides is still open, so the next scan reruns only that side.
type ledgerEmailRoute struct {
	Route string     `json:"route"`
	Open  emailSides `json:"open"`
	At    time.Time  `json:"at"`
}

func idxLedEmailRouteKey(userID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/eroute/%s/%s", userID, accountID, key))
}

func idxLedEmailRoutePrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/eroute/%s/", userID, accountID))
}

func loadLedgerEmailRoute(txn *badger.Txn, userID string, accountID uuid.UUID, key string) (ledgerEmailRoute, bool, error) {
	var r ledgerEmailRoute
	err := storage.GetJSON(txn, idxLedEmailRouteKey(userID, accountID, key), &r)
	if errors.Is(err, storage.ErrNotFound) {
		return ledgerEmailRoute{}, false, nil
	}
	return r, err == nil, err
}

// GetLedgerEmailRoute returns the stored route of a message; false when it
// has none (never routed, or every routed side is done).
func (s *Store) GetLedgerEmailRoute(_ context.Context, userID string, accountID uuid.UUID, key string) (ledgerEmailRoute, bool, error) {
	var (
		r     ledgerEmailRoute
		found bool
	)
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		r, found, err = loadLedgerEmailRoute(txn, userID, accountID, key)
		return err
	})
	return r, found, err
}

// closeLedgerEmailSides marks sides of a message as done; the route and the
// failure counter are deleted once no side is open.
func closeLedgerEmailSides(txn *badger.Txn, userID string, accountID uuid.UUID, key string, done emailSides) error {
	r, found, err := loadLedgerEmailRoute(txn, userID, accountID, key)
	if err != nil || !found {
		return err
	}
	if done.Order {
		r.Open.Order = false
	}
	if done.Entry {
		r.Open.Entry = false
	}
	if !r.Open.any() {
		if err := deleteIfPresent(txn, idxLedEmailExtractFailKey(userID, accountID, key)); err != nil {
			return err
		}
		return txn.Delete(idxLedEmailRouteKey(userID, accountID, key))
	}
	return storage.SetJSON(txn, idxLedEmailRouteKey(userID, accountID, key), r)
}

func hasKey(txn *badger.Txn, key []byte) (bool, error) {
	_, err := txn.Get(key)
	if errors.Is(err, badger.ErrKeyNotFound) {
		return false, nil
	}
	return err == nil, err
}

// queueIfDone queues the account's mailbox action for a message once every
// result of it is final: no routed side is open, no draft of it is pending,
// its order side ran and did not end as a message Kontor could not handle.
// It is the only caller of queueLedgerEmailAction. ref is nil for an upload.
func queueIfDone(txn *badger.Txn, userID string, account LedgerEmailAccount, key string, ref *emailMailboxRef) error {
	if ref == nil {
		return nil
	}
	if action, _ := account.processedAction(); action != EmailActionMove && action != EmailActionDelete {
		return nil
	}
	if r, found, err := loadLedgerEmailRoute(txn, userID, account.ID, key); err != nil || found && r.Open.any() {
		return err
	}
	if pending, err := hasKey(txn, ledEmailDraftMsgKey(userID, account.ID, key)); err != nil || pending {
		return err
	}
	var seen ledgerEmailSeen
	err := storage.GetJSON(txn, idxLedEmailSeenKey(userID, account.ID, key), &seen)
	switch {
	case err == nil:
		if seen.Reason == EmailSeenTooLarge || seen.Reason == EmailSeenUnreadable || seen.Reason == EmailSeenUnusable {
			return nil
		}
	case errors.Is(err, storage.ErrNotFound):
		// a draft from the former drafts folder whose message the order
		// scan has not seen yet: its action follows the order side
		if ordered, err := hasKey(txn, idxLedEmailMsgIDKey(userID, key)); err != nil || !ordered {
			return err
		}
	default:
		return err
	}
	return queueLedgerEmailAction(txn, account, userID, key, *ref)
}

// queueIfDoneByID is queueIfDone for an account that is loaded first; a
// deleted account queues nothing.
func queueIfDoneByID(txn *badger.Txn, userID string, accountID uuid.UUID, key string, ref *emailMailboxRef) error {
	if ref == nil {
		return nil
	}
	account, err := loadLedgerEmailAccount(txn, userID, accountID)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return queueIfDone(txn, userID, account, key, ref)
}

// emailRouted is the verdict of the router on one message.
type emailRouted struct {
	emailProcessed
	Route string
}

// RecordLedgerEmailRoutes stores the router's verdicts of a batch in one
// transaction. A message routed away from the order side gets the routed_out
// marker; one with a side to run gets a route; one routed none is done and
// its mailbox action is queued.
func (s *Store) RecordLedgerEmailRoutes(ctx context.Context, userID string, accountID uuid.UUID, msgs []emailRouted) error {
	if len(msgs) == 0 {
		return nil
	}
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if err := requireLedgerEmailAccountTxn(txn, userID, accountID); err != nil {
				return err
			}
			now := time.Now().UTC()
			for _, m := range msgs {
				open := sidesOf(m.Route)
				if open.any() {
					if err := storage.SetJSON(txn, idxLedEmailRouteKey(userID, accountID, m.Key), ledgerEmailRoute{Route: m.Route, Open: open, At: now}); err != nil {
						return err
					}
				}
				if open.Order {
					continue
				}
				if err := storage.SetJSON(txn, idxLedEmailSeenKey(userID, accountID, m.Key), ledgerEmailSeen{Reason: EmailSeenRoutedOut, At: now}); err != nil {
					return err
				}
				if err := deleteIfPresent(txn, idxLedEmailExtractFailKey(userID, accountID, m.Key)); err != nil {
					return err
				}
				if err := queueIfDoneByID(txn, userID, accountID, m.Key, m.Mailbox); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// CloseLedgerEmailSides marks sides of a message as done without a stored
// result (the classifier found nothing worth a draft, the order exists
// already) and queues the mailbox action when nothing is left.
func (s *Store) CloseLedgerEmailSides(ctx context.Context, userID string, accountID uuid.UUID, m emailProcessed, done emailSides) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if err := closeLedgerEmailSides(txn, userID, accountID, m.Key, done); err != nil {
				return err
			}
			return queueIfDoneByID(txn, userID, accountID, m.Key, m.Mailbox)
		})
	})
}
