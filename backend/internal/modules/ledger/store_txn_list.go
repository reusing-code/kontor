package ledger

import (
	"bytes"
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
)

// Directions of LedgerTransactionListOptions; a zero amount is neither.
const (
	LedgerDirectionIn  = "in"
	LedgerDirectionOut = "out"
)

// Orders of LedgerTransactionListOptions. Ties are broken by the default
// order: booking date descending, then ID.
const (
	LedgerSortDate         = "date"
	LedgerSortDateAsc      = "date_asc"
	LedgerSortAmount       = "amount"
	LedgerSortAmountAsc    = "amount_asc"
	LedgerSortCounterparty = "counterparty"
)

// LedgerTransactionListOptions filters, sorts and pages the transaction
// lists; empty fields do not filter, and all filters must match.
type LedgerTransactionListOptions struct {
	AccountID *uuid.UUID
	// AccountIDs keeps the transactions of any of these accounts.
	AccountIDs []uuid.UUID
	// CategoryID keeps the transactions booked, as a whole or with a split
	// part, to this category or one below it. An unknown one matches nothing.
	CategoryID *uuid.UUID
	// Uncategorized keeps the transactions without a category that are not an
	// internal transfer either.
	Uncategorized bool
	ReviewStatus  string
	// DateFrom and DateTo bound the booking date, both inclusive.
	DateFrom string
	DateTo   string
	// MinAbsMinor and MaxAbsMinor bound the absolute amount, both inclusive.
	MinAbsMinor *int64
	MaxAbsMinor *int64
	Direction   string
	// Query is searched in counterparty, purpose and note, ignoring case.
	Query string
	// Sort is one of the LedgerSort orders, LedgerSortDate when empty.
	Sort string
	Page httputil.PageRequest
}

// LedgerTransactionSearch filters SearchLedgerTransactions; empty fields do
// not filter. Amount bounds compare the absolute amount in minor units.
type LedgerTransactionSearch struct {
	Query       string
	DateFrom    string
	DateTo      string
	MinAbsMinor *int64
	MaxAbsMinor *int64
	AccountID   *uuid.UUID
	// Limit is at most the maximum page size; 0 returns every match.
	Limit int
}

// ListLedgerTransactions returns every transaction of an account, unpaged.
func (s *Store) ListLedgerTransactions(ctx context.Context, userID string, accountID uuid.UUID) ([]LedgerTransaction, error) {
	page, err := s.ListLedgerTransactionsFiltered(ctx, userID, LedgerTransactionListOptions{AccountID: &accountID, Page: httputil.PageRequest{All: true}})
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

// ListAllLedgerTransactions returns every transaction of the user, including
// those of an account that no longer exists, in key order.
func (s *Store) ListAllLedgerTransactions(_ context.Context, userID string) ([]LedgerTransaction, error) {
	var txns []LedgerTransaction
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		txns, err = collectLedgerTransactions(txn, userID)
		return err
	})
	return txns, err
}

// ListLedgerTransactionsFiltered returns the requested page of the matching
// transactions; its total counts all of them.
func (s *Store) ListLedgerTransactionsFiltered(_ context.Context, userID string, options LedgerTransactionListOptions) (httputil.Page[LedgerTransaction], error) {
	var filtered []LedgerTransaction
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		filtered, err = filterLedgerTransactions(txn, userID, options)
		return err
	})
	if err != nil {
		return httputil.Page[LedgerTransaction]{}, err
	}
	return httputil.PageOf(filtered, options.Page), nil
}

// SearchLedgerTransactions returns the newest matching transactions, at most
// Limit; truncated reports that more matched.
func (s *Store) SearchLedgerTransactions(ctx context.Context, userID string, q LedgerTransactionSearch) ([]LedgerTransaction, bool, error) {
	page, err := s.ListLedgerTransactionsFiltered(ctx, userID, LedgerTransactionListOptions{
		AccountID:   q.AccountID,
		DateFrom:    q.DateFrom,
		DateTo:      q.DateTo,
		MinAbsMinor: q.MinAbsMinor,
		MaxAbsMinor: q.MaxAbsMinor,
		Query:       q.Query,
		Page:        httputil.PageRequest{Limit: q.Limit, All: q.Limit <= 0},
	})
	if err != nil {
		return nil, false, err
	}
	return page.Items, page.Total > len(page.Items), nil
}

// filterLedgerTransactions returns the matching transactions of a full scan
// in the order of options.Sort; Page is not looked at.
func filterLedgerTransactions(txn *badger.Txn, userID string, options LedgerTransactionListOptions) ([]LedgerTransaction, error) {
	matches, err := ledgerTransactionMatcher(txn, userID, options)
	if err != nil {
		return nil, err
	}
	txns, err := collectLedgerTransactions(txn, userID)
	if err != nil {
		return nil, err
	}
	txns = slices.DeleteFunc(txns, func(t LedgerTransaction) bool { return !matches(t) })
	sortLedgerTransactionsBy(txns, options.Sort)
	return txns, nil
}

// ledgerTransactionMatcher returns the check for the filters of options.
func ledgerTransactionMatcher(txn *badger.Txn, userID string, options LedgerTransactionListOptions) (func(LedgerTransaction) bool, error) {
	accounts := make(map[uuid.UUID]struct{}, len(options.AccountIDs))
	for _, id := range options.AccountIDs {
		accounts[id] = struct{}{}
	}
	var categories map[uuid.UUID]struct{}
	if options.CategoryID != nil {
		all, err := collectLedgerCategories(txn, userID)
		if err != nil {
			return nil, err
		}
		categories = newLedgerCategoryTree(all).subtree(*options.CategoryID)
	}
	return func(t LedgerTransaction) bool {
		if options.AccountID != nil && t.AccountID != *options.AccountID {
			return false
		}
		if _, ok := accounts[t.AccountID]; len(accounts) > 0 && !ok {
			return false
		}
		if options.CategoryID != nil && !hasLedgerCategoryIn(t, categories) {
			return false
		}
		if options.Uncategorized && (t.CategoryID != nil || t.SpecialCategory != "") {
			return false
		}
		if options.ReviewStatus != "" && t.ReviewStatus != options.ReviewStatus {
			return false
		}
		if options.DateFrom != "" && t.BookingDate < options.DateFrom || options.DateTo != "" && t.BookingDate > options.DateTo {
			return false
		}
		abs := absMinor(t.AmountMinor)
		if options.MinAbsMinor != nil && abs < *options.MinAbsMinor || options.MaxAbsMinor != nil && abs > *options.MaxAbsMinor {
			return false
		}
		if options.Direction == LedgerDirectionIn && t.AmountMinor <= 0 || options.Direction == LedgerDirectionOut && t.AmountMinor >= 0 {
			return false
		}
		return options.Query == "" || containsFold(options.Query, t.CounterpartyName, t.Purpose, t.Note)
	}, nil
}

func containsFold(needle string, fields ...string) bool {
	needle = strings.ToLower(needle)
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	return false
}

// compareLedgerNewest is the default order: newest booking date first, then
// by ID.
func compareLedgerNewest(a, b LedgerTransaction) int {
	return cmp.Or(cmp.Compare(b.BookingDate, a.BookingDate), bytes.Compare(b.ID[:], a.ID[:]))
}

func sortLedgerTransactions(txns []LedgerTransaction) {
	slices.SortFunc(txns, compareLedgerNewest)
}

// isDefaultLedgerSort reports whether sort is the order the balances of the
// account list are defined in.
func isDefaultLedgerSort(sort string) bool {
	return sort == "" || sort == LedgerSortDate
}

func sortLedgerTransactionsBy(txns []LedgerTransaction, sort string) {
	compare := func(LedgerTransaction, LedgerTransaction) int { return 0 }
	switch sort {
	case LedgerSortDateAsc:
		compare = func(a, b LedgerTransaction) int { return cmp.Compare(a.BookingDate, b.BookingDate) }
	case LedgerSortAmount:
		compare = func(a, b LedgerTransaction) int { return cmp.Compare(absMinor(b.AmountMinor), absMinor(a.AmountMinor)) }
	case LedgerSortAmountAsc:
		compare = func(a, b LedgerTransaction) int { return cmp.Compare(absMinor(a.AmountMinor), absMinor(b.AmountMinor)) }
	case LedgerSortCounterparty:
		names := make(map[uuid.UUID]string, len(txns))
		for _, t := range txns {
			names[t.ID] = ledgerCounterpartyKey(t.CounterpartyName)
		}
		compare = func(a, b LedgerTransaction) int {
			nameA, nameB := names[a.ID], names[b.ID]
			if (nameA == "") != (nameB == "") {
				// no name goes last
				return cmp.Compare(len(nameB), len(nameA))
			}
			return cmp.Compare(nameA, nameB)
		}
	}
	slices.SortFunc(txns, func(a, b LedgerTransaction) int { return cmp.Or(compare(a, b), compareLedgerNewest(a, b)) })
}

// ledgerCounterpartyKey is a counterparty name without differences in case
// and whitespace.
func ledgerCounterpartyKey(name string) string {
	return strings.ToLower(collapseSpaces(name))
}
