package ledger

import (
	"context"
	"errors"
	"sort"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

type LedgerImportCommitResult struct {
	ImportedRows  int
	DuplicateRows int
}

var (
	// ErrLedgerImportIncomplete: the file belongs to an import that stopped
	// halfway; undoing that import frees the file.
	ErrLedgerImportIncomplete = errors.New("an earlier import of this file is incomplete; undo it first")
	// ErrLedgerImportUndone: the batch was undone while its rows were stored.
	ErrLedgerImportUndone = errors.New("the import was undone")
)

func (s *Store) GetLedgerImport(_ context.Context, userID string, id uuid.UUID) (LedgerImportBatch, error) {
	var batch LedgerImportBatch
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		batch, err = storage.Get[LedgerImportBatch](txn, ledImpKey(userID, id))
		return err
	})
	return batch, err
}

// CheckLedgerFileNew returns ErrLedgerFileImported or
// ErrLedgerImportIncomplete when an import holds the file.
func (s *Store) CheckLedgerFileNew(_ context.Context, userID string, sha256 string) error {
	return s.e.View(func(txn *badger.Txn) error {
		return checkLedgerFileNewTxn(txn, userID, sha256)
	})
}

func checkLedgerFileNewTxn(txn *badger.Txn, userID string, sha256 string) error {
	batch, err := ledgerImportByFileHashTxn(txn, userID, sha256)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return nil
	case err != nil:
		return err
	case batch.incomplete():
		return ErrLedgerImportIncomplete
	default:
		return ErrLedgerFileImported
	}
}

// ledgerImportByFileHashTxn returns the import that holds the file,
// storage.ErrNotFound also when its record is gone.
func ledgerImportByFileHashTxn(txn *badger.Txn, userID string, sha256 string) (LedgerImportBatch, error) {
	item, err := txn.Get(idxLedFileHashKey(userID, sha256))
	if errors.Is(err, badger.ErrKeyNotFound) {
		return LedgerImportBatch{}, storage.ErrNotFound
	}
	if err != nil {
		return LedgerImportBatch{}, err
	}
	id, err := item.ValueCopy(nil)
	if err != nil {
		return LedgerImportBatch{}, err
	}
	batchID, err := uuid.Parse(string(id))
	if err != nil {
		return LedgerImportBatch{}, err
	}
	return storage.Get[LedgerImportBatch](txn, ledImpKey(userID, batchID))
}

func (s *Store) LedgerTransactionFingerprintExists(_ context.Context, userID string, fingerprint string) (bool, error) {
	exists := false
	err := s.e.View(func(txn *badger.Txn) error {
		_, err := txn.Get(idxLedTxnFPKey(userID, fingerprint))
		if err == nil {
			exists = true
			return nil
		}
		if errors.Is(err, badger.ErrKeyNotFound) {
			return nil
		}
		return err
	})
	return exists, err
}

// CommitLedgerImport stores a restored batch. Unlike a file commit it takes
// transactions of an account that does not exist, and those whose fingerprint
// is only left from a deleted transaction: the backup knows better.
func (s *Store) CommitLedgerImport(ctx context.Context, userID string, batch LedgerImportBatch, txns []LedgerTransaction) (LedgerImportCommitResult, error) {
	return s.commitLedgerImport(ctx, userID, batch, txns, nil, true)
}

// CommitLedgerImportWithBalance stores the rows of a file as a batch, and the
// balance the file reported (nil: none) with the last of them.
//
// The rows go in chunks of ledgerCommitChunk per badger transaction, because
// a large file exceeds the size of one. Until the last chunk the batch is
// ImportStatusImporting; calling again with the same batch ID and rows
// continues after the last stored chunk. An import whose batch is undone in
// between stops with ErrLedgerImportUndone.
func (s *Store) CommitLedgerImportWithBalance(ctx context.Context, userID string, batch LedgerImportBatch, txns []LedgerTransaction, balance *LedgerBalanceSnapshot) (LedgerImportCommitResult, error) {
	return s.commitLedgerImport(ctx, userID, batch, txns, balance, false)
}

func (s *Store) commitLedgerImport(ctx context.Context, userID string, batch LedgerImportBatch, txns []LedgerTransaction, balance *LedgerBalanceSnapshot, restore bool) (LedgerImportCommitResult, error) {
	for first := true; ; first = false {
		if err := ctx.Err(); err != nil {
			return LedgerImportCommitResult{}, err
		}
		var stored LedgerImportBatch
		done := false
		err := retryConflicts(ctx, func() error {
			return s.e.Update(func(txn *badger.Txn) error {
				if !restore {
					if _, err := loadLedgerAccountTxn(txn, userID, batch.AccountID); err != nil {
						return err
					}
				}
				var err error
				if stored, err = openLedgerImportTxn(txn, userID, batch, first); err != nil {
					return err
				}
				// the counts say how many rows earlier chunks have handled
				start := min(stored.ImportedRows+stored.DuplicateRows, len(txns))
				end := min(start+ledgerCommitChunk, len(txns))
				if err := storeLedgerImportRowsTxn(txn, userID, &stored, txns[start:end], restore); err != nil {
					return err
				}
				done = end == len(txns)
				if done {
					stored.Status = batch.Status
					if balance != nil {
						if err := putLedgerBalanceSnapshotTxn(txn, userID, *balance); err != nil {
							return err
						}
					}
				}
				stored.UpdatedAt = batch.UpdatedAt
				return storage.SetJSON(txn, ledImpKey(userID, stored.ID), stored)
			})
		})
		if err != nil {
			return LedgerImportCommitResult{}, err
		}
		if done {
			return LedgerImportCommitResult{ImportedRows: stored.ImportedRows, DuplicateRows: stored.DuplicateRows}, nil
		}
	}
}

// openLedgerImportTxn returns the stored batch to add rows to. Only the first
// chunk of a call creates it and claims the file; every chunk reads the
// record, so an undo and an import never both go through.
func openLedgerImportTxn(txn *badger.Txn, userID string, batch LedgerImportBatch, first bool) (LedgerImportBatch, error) {
	stored, err := storage.Get[LedgerImportBatch](txn, ledImpKey(userID, batch.ID))
	switch {
	case err == nil && stored.Status == ImportStatusImporting:
		return stored, nil
	case err == nil && stored.Status == ImportStatusUndoing, errors.Is(err, storage.ErrNotFound) && !first:
		return LedgerImportBatch{}, ErrLedgerImportUndone
	case err == nil:
		return LedgerImportBatch{}, ErrLedgerFileImported
	case !errors.Is(err, storage.ErrNotFound):
		return LedgerImportBatch{}, err
	}
	if batch.FileSHA256 != "" {
		if err := checkLedgerFileNewTxn(txn, userID, batch.FileSHA256); err != nil {
			return LedgerImportBatch{}, err
		}
		if err := txn.Set(idxLedFileHashKey(userID, batch.FileSHA256), []byte(batch.ID.String())); err != nil {
			return LedgerImportBatch{}, err
		}
	}
	batch.Status = ImportStatusImporting
	batch.ImportedRows, batch.DuplicateRows = 0, 0
	return batch, touchLedgerAccountTxn(txn, userID, batch.AccountID)
}

// storeLedgerImportRowsTxn stores the rows that are new and counts all of them
// in batch.
func storeLedgerImportRowsTxn(txn *badger.Txn, userID string, batch *LedgerImportBatch, rows []LedgerTransaction, restore bool) error {
	isKnown := ledgerFingerprintKnownTxn
	if restore {
		isKnown = ledgerFingerprintUsedTxn
	}
	for _, row := range rows {
		t := normalizeLedgerTransaction(row)
		known, err := isKnown(txn, userID, t.Fingerprint)
		if err != nil {
			return err
		}
		if known {
			batch.DuplicateRows++
			continue
		}
		if err := insertLedgerImportedTxn(txn, userID, batch.ID, t); err != nil {
			return err
		}
		batch.ImportedRows++
	}
	return nil
}

// ledgerFingerprintKnownTxn reports whether the row was imported before, also
// when its transaction was deleted since.
func ledgerFingerprintKnownTxn(txn *badger.Txn, userID, fingerprint string) (bool, error) {
	return storage.KeyExists(txn, idxLedTxnFPKey(userID, fingerprint))
}

// ledgerFingerprintUsedTxn reports whether a stored transaction has the
// fingerprint.
func ledgerFingerprintUsedTxn(txn *badger.Txn, userID, fingerprint string) (bool, error) {
	item, err := txn.Get(idxLedTxnFPKey(userID, fingerprint))
	if errors.Is(err, badger.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	raw, err := item.ValueCopy(nil)
	if err != nil {
		return false, err
	}
	id, err := uuid.ParseBytes(raw)
	if err != nil {
		return false, err
	}
	return storage.KeyExists(txn, ledTxnKey(userID, id))
}

// insertLedgerImportedTxn writes txn/, idx/acc_txn/, idx/txn_fp/ and idx/imp_txn/ for one transaction.
// Its category was matched before; one deleted since is left out.
func insertLedgerImportedTxn(txn *badger.Txn, userID string, batchID uuid.UUID, t LedgerTransaction) error {
	if t.CategoryID != nil {
		exists, err := storage.KeyExists(txn, ledCatKey(userID, *t.CategoryID))
		if err != nil {
			return err
		}
		if !exists {
			clearMissingLedgerCategory(&t)
		}
	}
	if err := storeLedgerTransaction(txn, userID, t); err != nil {
		return err
	}
	if err := txn.Set(idxLedAccTxnKey(userID, t.AccountID, t.BookingDate, t.ID), []byte{}); err != nil {
		return err
	}
	if err := txn.Set(idxLedTxnFPKey(userID, t.Fingerprint), []byte(t.ID.String())); err != nil {
		return err
	}
	return txn.Set(idxLedImpTxnKey(userID, batchID, t.ID), []byte{})
}

func (s *Store) ListLedgerImports(_ context.Context, userID string) ([]LedgerImportBatch, error) {
	var batches []LedgerImportBatch
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		batches, err = storage.List[LedgerImportBatch](txn, ledImpPrefix(userID))
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(batches, func(i, j int) bool {
		if batches[i].CreatedAt.Equal(batches[j].CreatedAt) {
			return batches[i].ID.String() > batches[j].ID.String()
		}
		return batches[i].CreatedAt.After(batches[j].CreatedAt)
	})
	return batches, nil
}
