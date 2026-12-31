package ledger

import (
	"context"
	"errors"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// ErrLedgerImportBankSync is the refusal to undo a bank sync: the next sync
// would fetch the same rows again.
var ErrLedgerImportBankSync = errors.New("a bank sync cannot be undone, the next sync would import its transactions again")

// LedgerImportDeleteSummary is what undoing an import removes, for the
// confirmation.
type LedgerImportDeleteSummary struct {
	ledgerDeleteCounts
	Reviewed int `json:"reviewed"`
	Split    int `json:"split"`
}

func (s *Store) LedgerImportDeleteSummary(_ context.Context, userID string, id uuid.UUID) (LedgerImportDeleteSummary, error) {
	var summary LedgerImportDeleteSummary
	err := s.e.View(func(txn *badger.Txn) error {
		if _, err := loadUndoableLedgerImport(txn, userID, id); err != nil {
			return err
		}
		ids, err := importTransactionIDs(txn, userID, id, 0)
		if err != nil {
			return err
		}
		txns, err := loadPresentLedgerTransactions(txn, userID, ids)
		if err != nil {
			return err
		}
		summary.ledgerDeleteCounts = countLedgerDeletes(txns)
		for _, t := range txns {
			if t.ReviewStatus != LedgerTransactionReviewNeedsReview {
				summary.Reviewed++
			}
			if len(t.Splits) > 0 {
				summary.Split++
			}
		}
		return nil
	})
	return summary, err
}

func loadUndoableLedgerImport(txn *badger.Txn, userID string, id uuid.UUID) (LedgerImportBatch, error) {
	batch, err := storage.Get[LedgerImportBatch](txn, ledImpKey(userID, id))
	if err == nil && batch.SourceType == string(SourceEnableBanking) {
		err = ErrLedgerImportBankSync
	}
	return batch, err
}

// UndoLedgerImport removes the transactions of a file import that are left,
// the balance it stored and its batch, so the file can be imported again. The
// account stays.
//
// The batch is marked first, which stops an import still adding rows to it.
// Then the transactions go in chunks and the batch last, once none is left. An
// interrupted undo can be repeated and continues where it stopped.
func (s *Store) UndoLedgerImport(ctx context.Context, userID string, id uuid.UUID) error {
	if err := retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			batch, err := loadUndoableLedgerImport(txn, userID, id)
			if err != nil {
				return err
			}
			batch.Status = ImportStatusUndoing
			return storage.SetJSON(txn, ledImpKey(userID, id), batch)
		})
	}); err != nil {
		return err
	}
	for done := false; !done; {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := retryConflicts(ctx, func() error {
			return s.e.Update(func(txn *badger.Txn) error {
				var err error
				done, err = s.undoLedgerImportChunkTxn(txn, userID, id)
				return err
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

// undoLedgerImportChunkTxn deletes some transactions of the batch, or the batch
// itself and returns true when it has none.
func (s *Store) undoLedgerImportChunkTxn(txn *badger.Txn, userID string, id uuid.UUID) (bool, error) {
	batch, err := storage.Get[LedgerImportBatch](txn, ledImpKey(userID, id))
	if errors.Is(err, storage.ErrNotFound) {
		// a parallel undo or account delete was faster
		return true, nil
	}
	if err != nil {
		return false, err
	}
	ids, err := importTransactionIDs(txn, userID, id, deleteAccountChunk)
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		return true, deleteLedgerImportRecordTxn(txn, userID, batch)
	}
	for _, txnID := range ids {
		if err := s.deleteLedgerTransactionTxn(txn, userID, batch.AccountID, txnID, freeFingerprint); err != nil {
			return false, err
		}
		// also the entry of a transaction that is gone or names another batch
		if err := txn.Delete(idxLedImpTxnKey(userID, id, txnID)); err != nil {
			return false, err
		}
	}
	return false, nil
}

func deleteLedgerImportRecordTxn(txn *badger.Txn, userID string, batch LedgerImportBatch) error {
	// The snapshot does not name its batch, but source and time are those of
	// the commit. One that replaced it on the same day has others and stays.
	snapshots, err := collectLedgerBalanceSnapshots(txn, ledBalAccountPrefix(userID, batch.AccountID))
	if err != nil {
		return err
	}
	for _, snapshot := range snapshots {
		if snapshot.Source != batch.SourceType || !snapshot.RecordedAt.Equal(batch.CreatedAt) {
			continue
		}
		if err := txn.Delete(ledBalKey(userID, batch.AccountID, snapshot.AsOf)); err != nil {
			return err
		}
	}
	if batch.FileSHA256 != "" {
		if err := deleteIfValue(txn, idxLedFileHashKey(userID, batch.FileSHA256), batch.ID.String()); err != nil {
			return err
		}
	}
	return txn.Delete(ledImpKey(userID, batch.ID))
}
