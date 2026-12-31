package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

var (
	ErrTransactionNotFound = fmt.Errorf("%w: transaction", storage.ErrNotFound)
	ErrTargetNotFound      = fmt.Errorf("%w: target", storage.ErrNotFound)
)

type LedgerReviewResult struct {
	Transaction LedgerTransaction
	Category    *LedgerCategory
}

func normalizeLedgerTransaction(t LedgerTransaction) LedgerTransaction {
	if t.ReviewStatus == "" {
		t.ReviewStatus = LedgerTransactionReviewNeedsReview
	}
	if t.CategorizationSource == "" {
		t.CategorizationSource = LedgerCategorizationNone
	}
	t.Links = NormalizeLedgerTransactionLinks(t.Links)
	t.References = NormalizeLedgerTransactionReferences(t.References)
	t.EmailOrderIDs = link.NormalizeIDs(t.EmailOrderIDs)
	if t.SpecialCategory == LedgerSpecialCategoryInternalTransfer && t.CategorizationSource == LedgerCategorizationNone {
		t.CategorizationSource = LedgerCategorizationManual
	}
	return t
}

func loadLedgerTransaction(txn *badger.Txn, userID string, id uuid.UUID) (LedgerTransaction, error) {
	t, err := storage.Get[LedgerTransaction](txn, ledTxnKey(userID, id))
	if err != nil {
		return t, err
	}
	return normalizeLedgerTransaction(t), nil
}

func storeLedgerTransaction(txn *badger.Txn, userID string, t LedgerTransaction) error {
	t = normalizeLedgerTransaction(t)
	return storage.SetJSON(txn, ledTxnKey(userID, t.ID), t)
}

func collectLedgerTransactions(txn *badger.Txn, userID string) ([]LedgerTransaction, error) {
	txns, err := storage.List[LedgerTransaction](txn, ledTxnPrefix(userID))
	if err != nil {
		return nil, err
	}
	for i := range txns {
		txns[i] = normalizeLedgerTransaction(txns[i])
	}
	return txns, nil
}

func (s *Store) GetLedgerTransaction(_ context.Context, userID string, id uuid.UUID) (LedgerTransaction, error) {
	var ledgerTxn LedgerTransaction
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		ledgerTxn, err = loadLedgerTransaction(txn, userID, id)
		return err
	})
	return ledgerTxn, err
}

// UpdateLedgerTransactionDetails sets the note and the links. References have
// their own calls, which may run at the same time.
func (s *Store) UpdateLedgerTransactionDetails(ctx context.Context, userID string, id uuid.UUID, input LedgerTransactionDetailsInput) (LedgerTransaction, error) {
	updatedAt := time.Now().UTC()
	var updated LedgerTransaction
	err := storage.RetryConflicts(ctx, referenceRetries, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			ledgerTxn, err := loadLedgerTransaction(txn, userID, id)
			if err != nil {
				return err
			}
			ledgerTxn.Note = input.Note
			ledgerTxn.Links = input.Links
			ledgerTxn.UpdatedAt = updatedAt
			if err := storeLedgerTransaction(txn, userID, ledgerTxn); err != nil {
				return err
			}
			updated = ledgerTxn
			return nil
		})
	})
	if err != nil {
		return LedgerTransaction{}, err
	}
	return updated, nil
}

func (s *Store) ReviewLedgerTransaction(_ context.Context, userID string, id uuid.UUID, input LedgerTransactionReviewInput) (LedgerReviewResult, error) {
	result := LedgerReviewResult{}
	now := time.Now().UTC()
	err := s.e.Update(func(txn *badger.Txn) error {
		ledgerTxn, err := loadLedgerTransaction(txn, userID, id)
		if err != nil {
			return err
		}

		var selectedCategory *LedgerCategory
		if input.CategoryID != nil {
			cat, err := loadLedgerCategory(txn, userID, *input.CategoryID)
			if err != nil {
				return err
			}
			selectedCategory = &cat
		}

		if input.NewCategory != nil {
			categoryID := uuid.New()
			newCategory := LedgerCategory{
				ID:         categoryID,
				Name:       input.NewCategory.Name,
				ParentID:   input.NewCategory.ParentID,
				MatchWords: input.NewCategory.MatchWords,
				CreatedAt:  now,
				UpdatedAt:  now,
			}
			if err := ensureLedgerCategoryParentValid(txn, userID, categoryID, newCategory.ParentID); err != nil {
				return err
			}
			if err := storeLedgerCategory(txn, userID, newCategory); err != nil {
				return err
			}
			selectedCategory = &newCategory
		}

		if selectedCategory == nil && ledgerTxn.CategoryID != nil {
			cat, err := loadLedgerCategory(txn, userID, *ledgerTxn.CategoryID)
			if err == nil {
				selectedCategory = &cat
			} else if !errors.Is(err, storage.ErrNotFound) {
				return err
			}
		}

		if len(input.AddMatchWords) > 0 {
			if selectedCategory == nil {
				return storage.ErrNotFound
			}
			selectedCategory.MatchWords = append(selectedCategory.MatchWords, input.AddMatchWords...)
			selectedCategory.MatchWords = NormalizeLedgerMatchWords(selectedCategory.MatchWords)
			selectedCategory.UpdatedAt = now
			if err := storeLedgerCategory(txn, userID, *selectedCategory); err != nil {
				return err
			}
		}

		if selectedCategory != nil {
			if ledgerTxn.TransferPairTransactionID != nil {
				return ErrLedgerTransferLinked
			}
			categoryID := selectedCategory.ID
			ledgerTxn.CategoryID = &categoryID
			ledgerTxn.SpecialCategory = ""
			ledgerTxn.CategorizationSource = LedgerCategorizationManual
		}
		ledgerTxn.ReviewStatus = LedgerTransactionReviewConfirmed
		ledgerTxn.UpdatedAt = now
		if err := storeLedgerTransaction(txn, userID, ledgerTxn); err != nil {
			return err
		}
		if err := txn.Delete(ledSugKey(userID, ledgerTxn.ID)); err != nil {
			return err
		}

		result.Transaction = ledgerTxn
		if selectedCategory != nil {
			catCopy := *selectedCategory
			result.Category = &catCopy
		}
		return nil
	})
	if err != nil {
		return LedgerReviewResult{}, err
	}
	return result, nil
}
