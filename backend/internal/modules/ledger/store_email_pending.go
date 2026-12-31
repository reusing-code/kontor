package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// emailMailboxRef is where a scan saw a message in its folder. A UID only
// means something together with the folder's UIDVALIDITY.
type emailMailboxRef struct {
	UID         uint32 `json:"uid,omitempty"`
	UIDValidity uint32 `json:"uidValidity,omitempty"`
}

// ledgerEmailPending is a processed message whose mailbox action (move or
// delete, as configured on the account when it runs) is still to be done.
type ledgerEmailPending struct {
	emailMailboxRef
	Attempts int       `json:"attempts,omitempty"`
	At       time.Time `json:"at"`
	// GivenUpAt is set after maxEmailActionAttempts refusals. The record
	// then only counts for the account view, until the user retries it.
	GivenUpAt *time.Time `json:"givenUpAt,omitempty"`
}

// ledgerEmailPendingEntry is a pending action with the dedup key of its message.
type ledgerEmailPendingEntry struct {
	Key string
	ledgerEmailPending
}

// emailProcessed is a message that was just processed: its dedup key and,
// when it came from a mailbox (not an upload), where the scan saw it.
type emailProcessed struct {
	Key     string
	Mailbox *emailMailboxRef
}

func idxLedEmailPendingKey(userID string, accountID uuid.UUID, key string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/epend/%s/%s/%s", userID, accountID, emailSourceOrders, key))
}

func idxLedEmailPendingSourcePrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/epend/%s/%s/", userID, accountID, emailSourceOrders))
}

func idxLedEmailPendingPrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/idx/epend/%s/", userID, accountID))
}

// queueLedgerEmailAction records the mailbox action for a message whose
// results the surrounding transaction makes final (see queueIfDone). Nothing
// is recorded while the action is keep, so turning an action on later does
// not reach back to messages processed before. A record that exists already,
// also a given-up one, starts over with the position the message has now.
func queueLedgerEmailAction(txn *badger.Txn, account LedgerEmailAccount, userID, key string, ref emailMailboxRef) error {
	if action, _ := account.processedAction(); action != EmailActionMove && action != EmailActionDelete {
		return nil
	}
	return storage.SetJSON(txn, idxLedEmailPendingKey(userID, account.ID, key),
		ledgerEmailPending{emailMailboxRef: ref, At: time.Now().UTC()})
}

// collectLedgerEmailPending returns all records of an account, given-up ones
// included.
func collectLedgerEmailPending(txn *badger.Txn, userID string, accountID uuid.UUID) ([]ledgerEmailPendingEntry, error) {
	var entries []ledgerEmailPendingEntry
	prefix := idxLedEmailPendingSourcePrefix(userID, accountID)
	err := storage.IteratePrefix(txn, prefix, func(key, val []byte) error {
		entry := ledgerEmailPendingEntry{Key: strings.TrimPrefix(string(key), string(prefix))}
		if err := json.Unmarshal(val, &entry.ledgerEmailPending); err != nil {
			return err
		}
		entries = append(entries, entry)
		return nil
	})
	return entries, err
}

func (s *Store) allLedgerEmailPending(userID string, accountID uuid.UUID) ([]ledgerEmailPendingEntry, error) {
	var entries []ledgerEmailPendingEntry
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		entries, err = collectLedgerEmailPending(txn, userID, accountID)
		return err
	})
	return entries, err
}

// ListLedgerEmailPending returns the mailbox actions of an account that are
// still to be done, oldest first; given-up ones are left out.
func (s *Store) ListLedgerEmailPending(_ context.Context, userID string, accountID uuid.UUID) ([]ledgerEmailPendingEntry, error) {
	entries, err := s.allLedgerEmailPending(userID, accountID)
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e ledgerEmailPendingEntry) bool { return e.GivenUpAt != nil })
	slices.SortStableFunc(entries, func(a, b ledgerEmailPendingEntry) int { return a.At.Compare(b.At) })
	return entries, nil
}

// CountLedgerEmailGivenUp returns how many mailbox actions of an account were
// given up.
func (s *Store) CountLedgerEmailGivenUp(_ context.Context, userID string, accountID uuid.UUID) (int, error) {
	entries, err := s.allLedgerEmailPending(userID, accountID)
	count := 0
	for _, e := range entries {
		if e.GivenUpAt != nil {
			count++
		}
	}
	return count, err
}

// RetryLedgerEmailPending makes all mailbox actions of an account pending
// again with their full number of attempts.
func (s *Store) RetryLedgerEmailPending(ctx context.Context, userID string, accountID uuid.UUID) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if _, err := loadLedgerEmailAccount(txn, userID, accountID); err != nil {
				return err
			}
			entries, err := collectLedgerEmailPending(txn, userID, accountID)
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.Attempts == 0 && e.GivenUpAt == nil {
					continue
				}
				e.Attempts, e.GivenUpAt = 0, nil
				if err := storage.SetJSON(txn, idxLedEmailPendingKey(userID, accountID, e.Key), e.ledgerEmailPending); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// DeleteLedgerEmailPending drops an action that is done or has no message.
func (s *Store) DeleteLedgerEmailPending(_ context.Context, userID string, accountID uuid.UUID, key string) error {
	return s.e.Update(func(txn *badger.Txn) error {
		return deleteIfPresent(txn, idxLedEmailPendingKey(userID, accountID, key))
	})
}

// RecordLedgerEmailPendingFailure counts a mailbox action the server refused
// and returns the new count; 0 when the record no longer exists. At
// maxEmailActionAttempts the action is given up.
func (s *Store) RecordLedgerEmailPendingFailure(ctx context.Context, userID string, accountID uuid.UUID, key string) (int, error) {
	attempts := 0
	err := retryConflicts(ctx, func() error {
		attempts = 0
		return s.e.Update(func(txn *badger.Txn) error {
			dbKey := idxLedEmailPendingKey(userID, accountID, key)
			var pending ledgerEmailPending
			err := storage.GetJSON(txn, dbKey, &pending)
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			pending.Attempts++
			attempts = pending.Attempts
			if attempts >= maxEmailActionAttempts {
				now := time.Now().UTC()
				pending.GivenUpAt = &now
			}
			return storage.SetJSON(txn, dbKey, pending)
		})
	})
	return attempts, err
}

// ClearLedgerEmailPending drops all actions of an account, given-up ones
// included, and returns how many there were.
func (s *Store) ClearLedgerEmailPending(_ context.Context, userID string, accountID uuid.UUID) (int, error) {
	count := 0
	err := s.e.Update(func(txn *badger.Txn) error {
		var keys [][]byte
		if err := storage.IteratePrefix(txn, idxLedEmailPendingSourcePrefix(userID, accountID), func(key, _ []byte) error {
			keys = append(keys, key)
			return nil
		}); err != nil {
			return err
		}
		count = len(keys)
		for _, key := range keys {
			if err := txn.Delete(key); err != nil {
				return err
			}
		}
		return nil
	})
	return count, err
}
