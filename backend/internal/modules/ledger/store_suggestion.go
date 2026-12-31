package ledger

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

const suggestionStoreAttempts = 5

func ledSugKey(userID string, txnID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/sug/%s", userID, txnID))
}

func ledSugPrefix(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/sug/", userID))
}

// isSuggestionCandidate reports whether a transaction is open for a category
// suggestion: unreviewed, uncategorized and not part of a transfer.
func isSuggestionCandidate(t LedgerTransaction) bool {
	return t.ReviewStatus == LedgerTransactionReviewNeedsReview &&
		t.CategoryID == nil &&
		t.SpecialCategory == "" &&
		t.TransferPairTransactionID == nil
}

func collectLedgerCategorySuggestions(txn *badger.Txn, userID string) (map[uuid.UUID]LedgerCategorySuggestion, error) {
	list, err := storage.List[LedgerCategorySuggestion](txn, ledSugPrefix(userID))
	if err != nil {
		return nil, err
	}
	items := make(map[uuid.UUID]LedgerCategorySuggestion, len(list))
	for _, sug := range list {
		items[sug.TransactionID] = sug
	}
	return items, nil
}

func storeLedgerCategorySuggestion(txn *badger.Txn, userID string, sug LedgerCategorySuggestion) error {
	return storage.SetJSON(txn, ledSugKey(userID, sug.TransactionID), sug)
}

type suggestionState struct {
	Categories   []LedgerCategory
	Transactions []LedgerTransaction
	Suggestions  map[uuid.UUID]LedgerCategorySuggestion
}

func (s *Store) loadSuggestionState(userID string) (suggestionState, error) {
	var state suggestionState
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		if state.Categories, err = collectLedgerCategories(txn, userID); err != nil {
			return err
		}
		if state.Transactions, err = collectLedgerTransactions(txn, userID); err != nil {
			return err
		}
		state.Suggestions, err = collectLedgerCategorySuggestions(txn, userID)
		return err
	})
	return state, err
}

// ReapplyLedgerMatchWords categorizes the open transactions that the current
// match words catch and returns how many.
func (s *Store) ReapplyLedgerMatchWords(ctx context.Context, userID string) (int, error) {
	var matches map[uuid.UUID]uuid.UUID
	err := s.e.View(func(txn *badger.Txn) error {
		categories, err := collectLedgerCategories(txn, userID)
		if err != nil {
			return err
		}
		transactions, err := collectLedgerTransactions(txn, userID)
		if err != nil {
			return err
		}
		matches = ruleMatches(categories, transactions)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return s.ApplyLedgerRuleMatches(ctx, userID, matches)
}

// ApplyLedgerRuleMatches categorizes transactions that a match-word rule now
// catches (transaction ID → category ID) and drops their suggestions. A
// transaction that is no longer a candidate is left alone. Many matches are
// stored in several badger transactions.
func (s *Store) ApplyLedgerRuleMatches(ctx context.Context, userID string, matches map[uuid.UUID]uuid.UUID) (int, error) {
	total := 0
	for ids := range slices.Chunk(slices.Collect(maps.Keys(matches)), ledgerCommitChunk) {
		applied, err := s.applyLedgerRuleMatches(ctx, userID, matches, ids)
		if err != nil {
			return total, err
		}
		total += applied
	}
	return total, nil
}

func (s *Store) applyLedgerRuleMatches(ctx context.Context, userID string, matches map[uuid.UUID]uuid.UUID, ids []uuid.UUID) (int, error) {
	applied := 0
	err := storage.RetryConflicts(ctx, suggestionStoreAttempts, func() error {
		applied = 0
		now := time.Now().UTC()
		return s.e.Update(func(txn *badger.Txn) error {
			for _, txnID := range ids {
				categoryID := matches[txnID]
				t, err := loadLedgerTransaction(txn, userID, txnID)
				if errors.Is(err, storage.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if !isSuggestionCandidate(t) {
					continue
				}
				if _, err := loadLedgerCategory(txn, userID, categoryID); errors.Is(err, storage.ErrNotFound) {
					continue
				} else if err != nil {
					return err
				}
				t.CategoryID = &categoryID
				t.CategorizationSource = LedgerCategorizationKeyword
				t.UpdatedAt = now
				if err := storeLedgerTransaction(txn, userID, t); err != nil {
					return err
				}
				if err := txn.Delete(ledSugKey(userID, txnID)); err != nil {
					return err
				}
				applied++
			}
			return nil
		})
	})
	return applied, err
}

// PutLedgerCategorySuggestions stores suggestions for transactions that are
// still candidates and returns the ones it stored.
func (s *Store) PutLedgerCategorySuggestions(ctx context.Context, userID string, sugs []LedgerCategorySuggestion) ([]LedgerCategorySuggestion, error) {
	var stored []LedgerCategorySuggestion
	err := storage.RetryConflicts(ctx, suggestionStoreAttempts, func() error {
		stored = stored[:0]
		return s.e.Update(func(txn *badger.Txn) error {
			for _, sug := range sugs {
				t, err := loadLedgerTransaction(txn, userID, sug.TransactionID)
				if errors.Is(err, storage.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if !isSuggestionCandidate(t) {
					continue
				}
				if err := storeLedgerCategorySuggestion(txn, userID, sug); err != nil {
					return err
				}
				stored = append(stored, sug)
			}
			return nil
		})
	})
	return stored, err
}

// LedgerSuggestionViews returns the suggestions to show for the given
// transactions: only for candidates and only when the category still exists.
func (s *Store) LedgerSuggestionViews(_ context.Context, userID string, txns []LedgerTransaction) (map[uuid.UUID]LedgerSuggestionView, error) {
	views := map[uuid.UUID]LedgerSuggestionView{}
	err := s.e.View(func(txn *badger.Txn) error {
		sugs, err := collectLedgerCategorySuggestions(txn, userID)
		if err != nil || len(sugs) == 0 {
			return err
		}
		categories, err := collectLedgerCategories(txn, userID)
		if err != nil {
			return err
		}
		exists := make(map[uuid.UUID]bool, len(categories))
		for _, c := range categories {
			exists[c.ID] = true
		}
		for _, t := range txns {
			sug, ok := sugs[t.ID]
			if !ok || sug.CategoryID == nil || !exists[*sug.CategoryID] || !isSuggestionCandidate(t) {
				continue
			}
			views[t.ID] = LedgerSuggestionView{CategoryID: *sug.CategoryID, Confidence: sug.Confidence, MatchWord: sug.MatchWord}
		}
		return nil
	})
	return views, err
}
