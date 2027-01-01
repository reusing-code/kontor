package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func loadLedgerEmailAccount(txn *badger.Txn, userID string, id uuid.UUID) (LedgerEmailAccount, error) {
	stored, err := storage.Get[storedLedgerEmailAccount](txn, ledEmailAccKey(userID, id))
	if err != nil {
		return LedgerEmailAccount{}, err
	}
	return stored.account(), nil
}

// requireLedgerEmailAccountTxn fails with storage.ErrNotFound when the account
// was deleted. Every write of a scan reads the account in its own transaction,
// so a scan that outlives its account leaves nothing behind.
func requireLedgerEmailAccountTxn(txn *badger.Txn, userID string, id uuid.UUID) error {
	exists, err := storage.KeyExists(txn, ledEmailAccKey(userID, id))
	if err == nil && !exists {
		return storage.ErrNotFound
	}
	return err
}

func storeLedgerEmailAccount(txn *badger.Txn, userID string, account LedgerEmailAccount) error {
	return storage.SetJSON(txn, ledEmailAccKey(userID, account.ID), storableEmailAccount(account))
}

func (s *Store) ListLedgerEmailAccounts(_ context.Context, userID string) ([]LedgerEmailAccount, error) {
	items := []LedgerEmailAccount{}
	err := s.e.View(func(txn *badger.Txn) error {
		stored, err := storage.List[storedLedgerEmailAccount](txn, ledEmailAccPrefix(userID))
		if err != nil {
			return err
		}
		for _, a := range stored {
			items = append(items, a.account())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if strings.EqualFold(items[i].Name, items[j].Name) {
			return items[i].CreatedAt.Before(items[j].CreatedAt)
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	return items, nil
}

func (s *Store) GetLedgerEmailAccount(_ context.Context, userID string, id uuid.UUID) (LedgerEmailAccount, error) {
	var account LedgerEmailAccount
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		account, err = loadLedgerEmailAccount(txn, userID, id)
		return err
	})
	return account, err
}

func (s *Store) CreateLedgerEmailAccount(_ context.Context, userID string, account LedgerEmailAccount) error {
	return s.e.Update(func(txn *badger.Txn) error {
		if _, err := txn.Get(ledEmailAccKey(userID, account.ID)); err == nil {
			return storage.ErrConflict
		} else if !errors.Is(err, badger.ErrKeyNotFound) {
			return err
		}
		return storeLedgerEmailAccount(txn, userID, account)
	})
}

func (s *Store) UpdateLedgerEmailAccount(_ context.Context, userID string, account LedgerEmailAccount) error {
	return s.e.Update(func(txn *badger.Txn) error {
		if _, err := txn.Get(ledEmailAccKey(userID, account.ID)); err != nil {
			if errors.Is(err, badger.ErrKeyNotFound) {
				return storage.ErrNotFound
			}
			return err
		}
		return storeLedgerEmailAccount(txn, userID, account)
	})
}

// ModifyLedgerEmailAccount applies fn to the stored account in one
// transaction, so concurrent scan-state writes are not lost. When the
// account needs a rescan afterwards, the markers and counters keyed by UID go:
// in another folder the same UIDs are other messages. With the action
// keep the queued mailbox actions go too.
func (s *Store) ModifyLedgerEmailAccount(ctx context.Context, userID string, id uuid.UUID, fn func(*LedgerEmailAccount)) (LedgerEmailAccount, error) {
	var updated LedgerEmailAccount
	err := retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			account, err := loadLedgerEmailAccount(txn, userID, id)
			if err != nil {
				return err
			}
			before := account
			fn(&account)
			updated = account
			if before.needsRescan(account) {
				if err := deleteLedgerEmailUIDMarkers(txn, userID, id); err != nil {
					return err
				}
			}
			if action, _ := account.processedAction(); action == EmailActionKeep {
				if err := deleteKeysWithPrefix(txn, idxLedEmailPendingPrefix(userID, id), nil); err != nil {
					return err
				}
			}
			return storeLedgerEmailAccount(txn, userID, account)
		})
	})
	return updated, err
}

// RecordLedgerEmailRejection counts how often the server refused to deliver a
// message and returns the new count.
func (s *Store) RecordLedgerEmailRejection(ctx context.Context, userID string, accountID uuid.UUID, key string) (int, error) {
	return s.incrementCounter(ctx, userID, accountID, idxLedEmailRejectKey(userID, accountID, key))
}

// RecordLedgerEmailExtractionFailure counts how often a message could not be
// parsed or the model gave no usable answer for it, and returns the new count.
func (s *Store) RecordLedgerEmailExtractionFailure(ctx context.Context, userID string, accountID uuid.UUID, key string) (int, error) {
	return s.incrementCounter(ctx, userID, accountID, idxLedEmailExtractFailKey(userID, accountID, key))
}

func (s *Store) incrementCounter(ctx context.Context, userID string, accountID uuid.UUID, k []byte) (int, error) {
	count := 0
	err := retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			count = 0
			if err := requireLedgerEmailAccountTxn(txn, userID, accountID); err != nil {
				return err
			}
			item, err := txn.Get(k)
			switch {
			case errors.Is(err, badger.ErrKeyNotFound):
			case err != nil:
				return err
			default:
				if err := item.Value(func(val []byte) error {
					count, _ = strconv.Atoi(string(val))
					return nil
				}); err != nil {
					return err
				}
			}
			count++
			return txn.Set(k, []byte(strconv.Itoa(count)))
		})
	})
	return count, err
}

// SetLedgerEmailAccountScanState records a scan outcome without touching any
// other account field, so edits made while the scan ran are not reverted. A
// scan that outlived an edit after which the account needs a rescan only
// leaves its status: its anchor and cursor belong to the settings of before,
// and the account stays due.
func (s *Store) SetLedgerEmailAccountScanState(ctx context.Context, userID string, id uuid.UUID, state LedgerEmailScanState) error {
	return retryConflicts(ctx, func() error { return s.setLedgerEmailAccountScanState(userID, id, state) })
}

func (s *Store) setLedgerEmailAccountScanState(userID string, id uuid.UUID, state LedgerEmailScanState) error {
	return s.e.Update(func(txn *badger.Txn) error {
		account, err := loadLedgerEmailAccount(txn, userID, id)
		if err != nil {
			return err
		}
		if state.Scanned != nil {
			if state.Scanned.needsRescan(account) {
				state = LedgerEmailScanState{Status: state.Status}
			} else {
				account.ScanCursor, account.ScanAnchor = state.Cursor, state.Anchor
			}
		}
		if account.LastScanStatusMessage == state.Status && state.AttemptedAt == nil && state.CompletedAt == nil {
			return nil
		}
		account.LastScanStatusMessage = state.Status
		if state.AttemptedAt != nil {
			account.LastScanAttemptAt = state.AttemptedAt
			account.ScanResumePending = state.Resume
		}
		if state.CompletedAt != nil {
			account.LastScanAt = state.CompletedAt
		}
		account.UpdatedAt = time.Now().UTC()
		return storeLedgerEmailAccount(txn, userID, account)
	})
}

// GetLedgerEmailScanStatus returns the last finished scan of an account;
// false when none was stored.
func (s *Store) GetLedgerEmailScanStatus(_ context.Context, userID string, accountID uuid.UUID) (LedgerEmailScanStatus, bool, error) {
	var status LedgerEmailScanStatus
	err := s.e.View(func(txn *badger.Txn) error {
		return storage.GetJSON(txn, ledEmailScanKey(userID, accountID), &status)
	})
	if errors.Is(err, storage.ErrNotFound) {
		return LedgerEmailScanStatus{}, false, nil
	}
	return status, err == nil, err
}

// FinishLedgerEmailScan stores the status of a finished scan; a deleted
// account gets none. scanned is the account the scan started with: when the
// account needs a rescan by now, the UID markers the scan wrote after the edit
// are dropped as well.
func (s *Store) FinishLedgerEmailScan(ctx context.Context, userID string, scanned LedgerEmailAccount, status LedgerEmailScanStatus) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			account, err := loadLedgerEmailAccount(txn, userID, scanned.ID)
			if errors.Is(err, storage.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if scanned.needsRescan(account) {
				if err := deleteLedgerEmailUIDMarkers(txn, userID, scanned.ID); err != nil {
					return err
				}
			}
			return storage.SetJSON(txn, ledEmailScanKey(userID, scanned.ID), status)
		})
	})
}

func (s *Store) DeleteLedgerEmailAccount(_ context.Context, userID string, id uuid.UUID) error {
	return s.e.Update(func(txn *badger.Txn) error {
		account, err := loadLedgerEmailAccount(txn, userID, id)
		if err != nil {
			return err
		}
		orders, err := collectLedgerEmailOrdersByAccount(txn, userID, account.ID)
		if err != nil {
			return err
		}
		for _, order := range orders {
			if err := unlinkLedgerEmailOrderTxn(txn, userID, order.ID); err != nil {
				return err
			}
			if err := txn.Delete(ledEmailOrderKey(userID, order.ID)); err != nil {
				return err
			}
			if err := txn.Delete(idxLedEmailAccOrderKey(userID, order.EmailAccountID, order.ID)); err != nil && !errors.Is(err, badger.ErrKeyNotFound) {
				return err
			}
			if strings.TrimSpace(order.EmailMessageID) != "" {
				if err := txn.Delete(idxLedEmailMsgIDKey(userID, order.EmailMessageID)); err != nil && !errors.Is(err, badger.ErrKeyNotFound) {
					return err
				}
			}
		}
		if err := deleteLedgerEmailSeen(txn, userID, id); err != nil {
			return err
		}
		if err := deleteLedgerEmailDraftData(txn, userID, id); err != nil {
			return err
		}
		if err := deleteIfPresent(txn, ledEmailScanKey(userID, id)); err != nil {
			return err
		}
		return txn.Delete(ledEmailAccKey(userID, id))
	})
}

func deleteLedgerEmailSeen(txn *badger.Txn, userID string, accountID uuid.UUID) error {
	for _, prefix := range [][]byte{
		idxLedEmailSeenPrefix(userID, accountID),
		idxLedEmailRejectPrefix(userID, accountID),
		idxLedEmailExtractFailPrefix(userID, accountID),
		idxLedEmailPendingPrefix(userID, accountID),
		idxLedEmailRoutePrefix(userID, accountID),
	} {
		if err := deleteKeysWithPrefix(txn, prefix, nil); err != nil {
			return err
		}
	}
	return nil
}

// emailUIDKeyPrefix starts the key of a message whose headers could not be
// read, so that only its UID identifies it.
const emailUIDKeyPrefix = "uid:"

// deleteLedgerEmailUIDMarkers drops what is known about messages by UID
// only. Everything keyed by the dedup key stays valid in any folder.
func deleteLedgerEmailUIDMarkers(txn *badger.Txn, userID string, accountID uuid.UUID) error {
	if err := deleteKeysWithPrefix(txn, idxLedEmailSeenKey(userID, accountID, emailUIDKeyPrefix), nil); err != nil {
		return err
	}
	return deleteKeysWithPrefix(txn, idxLedEmailRejectKey(userID, accountID, emailUIDKeyPrefix), nil)
}

// HasLedgerEmailSeen reports whether a message of the account was processed
// without producing an order.
func (s *Store) HasLedgerEmailSeen(_ context.Context, userID string, accountID uuid.UUID, key string) (bool, error) {
	seen := false
	err := s.e.View(func(txn *badger.Txn) error {
		_, err := txn.Get(idxLedEmailSeenKey(userID, accountID, key))
		if errors.Is(err, badger.ErrKeyNotFound) {
			return nil
		}
		seen = err == nil
		return err
	})
	return seen, err
}

// MarkLedgerEmailsSeen records messages whose order side needs no further
// processing, in one transaction, and drops their extraction failure
// counters. A message that cannot be read or is too large is done on every
// side; after unusable answers only its order side is.
func (s *Store) MarkLedgerEmailsSeen(ctx context.Context, userID string, accountID uuid.UUID, reason string, keys ...string) error {
	msgs := make([]emailProcessed, 0, len(keys))
	for _, key := range keys {
		msgs = append(msgs, emailProcessed{Key: key})
	}
	return s.markLedgerEmailsSeen(ctx, userID, accountID, reason, msgs, false)
}

// MarkLedgerEmailsProcessed is MarkLedgerEmailsSeen for messages the scan
// dealt with as intended (not an order): in the same transaction it queues
// the account's mailbox action for those whose results are all final.
func (s *Store) MarkLedgerEmailsProcessed(ctx context.Context, userID string, accountID uuid.UUID, reason string, msgs ...emailProcessed) error {
	return s.markLedgerEmailsSeen(ctx, userID, accountID, reason, msgs, true)
}

func (s *Store) markLedgerEmailsSeen(ctx context.Context, userID string, accountID uuid.UUID, reason string, msgs []emailProcessed, queue bool) error {
	if len(msgs) == 0 {
		return nil
	}
	data, err := json.Marshal(ledgerEmailSeen{Reason: reason, At: time.Now().UTC()})
	if err != nil {
		return err
	}
	unhandled := reason == EmailSeenTooLarge || reason == EmailSeenUnreadable
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			if err := requireLedgerEmailAccountTxn(txn, userID, accountID); err != nil {
				return err
			}
			for _, m := range msgs {
				if err := txn.Set(idxLedEmailSeenKey(userID, accountID, m.Key), data); err != nil {
					return err
				}
				if err := deleteIfPresent(txn, idxLedEmailExtractFailKey(userID, accountID, m.Key)); err != nil {
					return err
				}
				if unhandled {
					if err := deleteIfPresent(txn, idxLedEmailRouteKey(userID, accountID, m.Key)); err != nil {
						return err
					}
					continue
				}
				if err := closeLedgerEmailSides(txn, userID, accountID, m.Key, emailSides{Order: true}); err != nil {
					return err
				}
				if !queue {
					continue
				}
				if err := queueIfDoneByID(txn, userID, accountID, m.Key, m.Mailbox); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
