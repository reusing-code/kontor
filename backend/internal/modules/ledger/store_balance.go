package ledger

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func ledBalKey(userID string, accountID uuid.UUID, asOf string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/bal/%s/%s", userID, accountID, asOf))
}

func ledBalAccountPrefix(userID string, accountID uuid.UUID) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/bal/%s/", userID, accountID))
}

func ledBalPrefix(userID string) []byte {
	return []byte(fmt.Sprintf("u/%s/mod/ledger/bal/", userID))
}

// putLedgerBalanceSnapshotTxn stores the snapshot, replacing one of the same
// account and day. The account must exist.
func putLedgerBalanceSnapshotTxn(txn *badger.Txn, userID string, snapshot LedgerBalanceSnapshot) error {
	if err := snapshot.validate(); err != nil {
		return err
	}
	if _, err := loadLedgerAccountTxn(txn, userID, snapshot.AccountID); err != nil {
		return err
	}
	if err := touchLedgerAccountTxn(txn, userID, snapshot.AccountID); err != nil {
		return err
	}
	return storage.SetJSON(txn, ledBalKey(userID, snapshot.AccountID, snapshot.AsOf), snapshot)
}

// collectLedgerBalanceSnapshots returns the snapshots under prefix, sorted by
// account and date (the key order).
func collectLedgerBalanceSnapshots(txn *badger.Txn, prefix []byte) ([]LedgerBalanceSnapshot, error) {
	return storage.List[LedgerBalanceSnapshot](txn, prefix)
}

// accountLedgerTransactions loads an account's transactions through its
// booking-date index.
func accountLedgerTransactions(txn *badger.Txn, userID string, accountID uuid.UUID) ([]LedgerTransaction, error) {
	ids, err := accountTransactionIDs(txn, userID, accountID, 0)
	if err != nil {
		return nil, err
	}
	return loadPresentLedgerTransactions(txn, userID, ids)
}

// loadPresentLedgerTransactions loads the transactions of an index, leaving
// out entries without a record.
func loadPresentLedgerTransactions(txn *badger.Txn, userID string, ids []uuid.UUID) ([]LedgerTransaction, error) {
	txns := make([]LedgerTransaction, 0, len(ids))
	for _, id := range ids {
		t, err := loadLedgerTransaction(txn, userID, id)
		if errors.Is(err, storage.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		txns = append(txns, t)
	}
	return txns, nil
}

func (s *Store) PutLedgerBalanceSnapshot(ctx context.Context, userID string, snapshot LedgerBalanceSnapshot) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			return putLedgerBalanceSnapshotTxn(txn, userID, snapshot)
		})
	})
}

// DeleteManualLedgerBalanceSnapshot deletes a snapshot the user entered by
// hand; ErrLedgerBalanceNotManual for one from an import or a sync.
func (s *Store) DeleteManualLedgerBalanceSnapshot(ctx context.Context, userID string, accountID uuid.UUID, asOf string) error {
	return retryConflicts(ctx, func() error {
		return s.e.Update(func(txn *badger.Txn) error {
			var snapshot LedgerBalanceSnapshot
			if err := storage.GetJSON(txn, ledBalKey(userID, accountID, asOf), &snapshot); err != nil {
				return err
			}
			if snapshot.Source != LedgerBalanceSourceManual {
				return ErrLedgerBalanceNotManual
			}
			return txn.Delete(ledBalKey(userID, accountID, asOf))
		})
	})
}

func (s *Store) ListLedgerBalanceSnapshots(_ context.Context, userID string, accountID uuid.UUID) ([]LedgerBalanceSnapshot, error) {
	var snapshots []LedgerBalanceSnapshot
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		snapshots, err = collectLedgerBalanceSnapshots(txn, ledBalAccountPrefix(userID, accountID))
		return err
	})
	return snapshots, err
}

// ListAllLedgerBalanceSnapshots returns every snapshot of the user (export).
func (s *Store) ListAllLedgerBalanceSnapshots(_ context.Context, userID string) ([]LedgerBalanceSnapshot, error) {
	var snapshots []LedgerBalanceSnapshot
	err := s.e.View(func(txn *badger.Txn) error {
		var err error
		snapshots, err = collectLedgerBalanceSnapshots(txn, ledBalPrefix(userID))
		return err
	})
	return snapshots, err
}

// GetLedgerAccountBalance returns the account's balance, nil when it has no
// snapshot.
func (s *Store) GetLedgerAccountBalance(_ context.Context, userID string, accountID uuid.UUID) (*LedgerAccountBalance, error) {
	var balance *LedgerAccountBalance
	err := s.e.View(func(txn *badger.Txn) error {
		snapshots, err := collectLedgerBalanceSnapshots(txn, ledBalAccountPrefix(userID, accountID))
		if err != nil || len(snapshots) == 0 {
			return err
		}
		txns, err := accountLedgerTransactions(txn, userID, accountID)
		if err != nil {
			return err
		}
		balance = computeLedgerAccountBalance(snapshots, txns)
		return nil
	})
	return balance, err
}

// ListLedgerAccountBalances returns the balance of every account that has a
// snapshot.
func (s *Store) ListLedgerAccountBalances(_ context.Context, userID string) (map[uuid.UUID]LedgerAccountBalance, error) {
	balances := map[uuid.UUID]LedgerAccountBalance{}
	err := s.e.View(func(txn *badger.Txn) error {
		snapshots, err := collectLedgerBalanceSnapshots(txn, ledBalPrefix(userID))
		if err != nil || len(snapshots) == 0 {
			return err
		}
		byAccount := map[uuid.UUID][]LedgerBalanceSnapshot{}
		for _, snapshot := range snapshots {
			byAccount[snapshot.AccountID] = append(byAccount[snapshot.AccountID], snapshot)
		}
		for accountID, accountSnapshots := range byAccount {
			txns, err := accountLedgerTransactions(txn, userID, accountID)
			if err != nil {
				return err
			}
			if balance := computeLedgerAccountBalance(accountSnapshots, txns); balance != nil {
				balances[accountID] = *balance
			}
		}
		return nil
	})
	return balances, err
}

// LedgerPageBalance is the balance around one page of an account's
// transaction list: ClosingMinor after its newest transaction (top),
// OpeningMinor before its oldest one (bottom).
type LedgerPageBalance struct {
	ClosingMinor int64 `json:"closingMinor"`
	OpeningMinor int64 `json:"openingMinor"`
}

// LedgerAccountTransactionPage is a page of an account's matching
// transactions with the balances. Balance is nil when the account has no
// snapshot; PageBalance is also nil outside the default order and for a page
// without transactions of a filtered list.
type LedgerAccountTransactionPage struct {
	httputil.Page[LedgerTransaction]
	PageBalance *LedgerPageBalance
	Balance     *LedgerAccountBalance
}

// ListLedgerAccountTransactionsPage returns the requested page of an account's
// matching transactions and the balances around it; the account filters of
// options are not looked at.
func (s *Store) ListLedgerAccountTransactionsPage(_ context.Context, userID string, accountID uuid.UUID, options LedgerTransactionListOptions) (LedgerAccountTransactionPage, error) {
	options.AccountID, options.AccountIDs = nil, nil
	var page LedgerAccountTransactionPage
	err := s.e.View(func(txn *badger.Txn) error {
		listed, err := filterLedgerTransactions(txn, userID, LedgerTransactionListOptions{AccountID: &accountID})
		if err != nil {
			return err
		}
		matches, err := ledgerTransactionMatcher(txn, userID, options)
		if err != nil {
			return err
		}
		matched := slices.DeleteFunc(slices.Clone(listed), func(t LedgerTransaction) bool { return !matches(t) })
		if !isDefaultLedgerSort(options.Sort) {
			sortLedgerTransactionsBy(matched, options.Sort)
		}
		page.Page = httputil.PageOf(matched, options.Page)
		snapshots, err := collectLedgerBalanceSnapshots(txn, ledBalAccountPrefix(userID, accountID))
		if err != nil {
			return err
		}
		page.Balance = computeLedgerAccountBalance(snapshots, listed)
		if page.Balance != nil && isDefaultLedgerSort(options.Sort) {
			page.PageBalance = ledgerPageBalance(page.Balance.CurrentMinor, listed, page.Page)
		}
		return nil
	})
	return page, err
}

// ledgerPageBalance takes back from the current balance every transaction
// listed above the page. listed holds all transactions of the account in the
// default order, so the transactions a filter hides count as well.
func ledgerPageBalance(current int64, listed []LedgerTransaction, page httputil.Page[LedgerTransaction]) *LedgerPageBalance {
	start, end := page.Offset, page.Offset+len(page.Items)
	if page.Total != len(listed) {
		if len(page.Items) == 0 {
			return nil
		}
		position := func(t LedgerTransaction) int {
			return slices.IndexFunc(listed, func(other LedgerTransaction) bool { return other.ID == t.ID })
		}
		start, end = position(page.Items[0]), position(page.Items[len(page.Items)-1])+1
	}
	closing := current - sumAmounts(listed[:start])
	return &LedgerPageBalance{ClosingMinor: closing, OpeningMinor: closing - sumAmounts(listed[start:end])}
}

func sumAmounts(txns []LedgerTransaction) int64 {
	var sum int64
	for _, t := range txns {
		sum += t.AmountMinor
	}
	return sum
}
