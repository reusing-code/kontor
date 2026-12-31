package ledger

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// deleteTransactionData deletes the accounts and transactions keep refuses,
// with what other records have about them.
func (s *Store) deleteTransactionData(ctx context.Context, userID string, keep func(key []byte) bool) error {
	accounts, err := s.ListLedgerAccounts(ctx, userID)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if keep(ledAccKey(userID, account.ID)) {
			continue
		}
		if err := s.DeleteLedgerAccount(ctx, userID, account.ID); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}

	// transactions without an account
	var ids []uuid.UUID
	if err := s.e.View(func(txn *badger.Txn) error {
		all, err := trailingTransactionIDs(txn, ledTxnPrefix(userID), 0)
		ids = slices.DeleteFunc(all, func(id uuid.UUID) bool { return keep(ledTxnKey(userID, id)) })
		return err
	}); err != nil {
		return err
	}
	for chunk := range slices.Chunk(ids, deleteAccountChunk) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := retryConflicts(ctx, func() error {
			return s.e.Update(func(txn *badger.Txn) error {
				for _, id := range chunk {
					t, err := loadLedgerTransaction(txn, userID, id)
					if errors.Is(err, storage.ErrNotFound) {
						continue
					}
					if err != nil {
						return err
					}
					if err := s.deleteLedgerTransactionTxn(txn, userID, t.AccountID, id, freeFingerprint); err != nil {
						return err
					}
				}
				return nil
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

// isBankConnectionKey reports the records of bank connections: they hold the
// only means to close the consent at the bank.
func isBankConnectionKey(userID string, key []byte) bool {
	return bytes.HasPrefix(key, ledBankConnPrefix(userID))
}
