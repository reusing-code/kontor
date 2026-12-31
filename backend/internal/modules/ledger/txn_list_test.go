package ledger

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// listFixture is a ledger with one transaction per filter case, known by its
// purpose.
type listFixture struct {
	s                       *testStores
	mux                     http.Handler
	main, savings           uuid.UUID
	living, rent, warm, eat uuid.UUID
}

func newListFixture(t *testing.T) listFixture {
	t.Helper()
	h, s := newTestHandler(t)
	f := listFixture{s: s, mux: newMux(h), main: addAccount(t, s, "Main"), savings: addAccount(t, s, "Savings")}
	f.living = addCategoryWith(t, s, "Living", nil)
	f.rent = addCategoryWith(t, s, "Rent", &f.living)
	f.warm = addCategoryWith(t, s, "Heating", &f.rent)
	f.eat = addCategoryWith(t, s, "Food", nil)

	const open, done = LedgerTransactionReviewNeedsReview, LedgerTransactionReviewConfirmed
	txn := func(purpose, date string, amount int64, name, status string, category *uuid.UUID) LedgerTransaction {
		return LedgerTransaction{
			ID: uuid.New(), BookingDate: date, AmountMinor: amount, Currency: "EUR", CounterpartyName: name,
			Purpose: purpose, ReviewStatus: status, CategoryID: category,
		}
	}
	split := txn("split", "2026-03-04", -9_000, "Market", done, &f.eat)
	split.Splits = []LedgerTransactionSplit{{AmountMinor: -2_000, CategoryID: &f.rent}}
	noted := txn("noted", "2026-03-03", -500, "Bakery", open, nil)
	noted.Note = "Birthday CAKE"
	transfer := txn("transfer", "2026-03-02", 20_000, "Me", done, nil)
	transfer.SpecialCategory = LedgerSpecialCategoryInternalTransfer
	mainTxns := []LedgerTransaction{
		txn("flat", "2026-03-06", -80_000, "Landlord", done, &f.rent),
		txn("gas", "2026-03-05", -10_000, "Utility", open, &f.warm),
		split, noted, transfer,
	}
	savingsTxns := []LedgerTransaction{
		txn("house", "2026-03-04", -30_000, "Hardware store", done, &f.living),
		txn("salary", "2026-03-01", 250_000, "Employer", open, nil),
	}
	for account, txns := range map[uuid.UUID][]LedgerTransaction{f.main: mainTxns, f.savings: savingsTxns} {
		for i := range txns {
			txns[i].AccountID = account
		}
		commitTransactions(t, s, account, txns...)
	}
	return f
}

func purposes(txns []LedgerTransaction) []string {
	out := make([]string, len(txns))
	for i, t := range txns {
		out[i] = t.Purpose
	}
	return out
}

func TestLedgerTransactionFilters(t *testing.T) {
	f := newListFixture(t)
	for _, tt := range []struct {
		name    string
		options LedgerTransactionListOptions
		want    []string
	}{
		{"category with descendants and split parts", LedgerTransactionListOptions{CategoryID: &f.living}, []string{"flat", "gas", "house", "split"}},
		{"middle category", LedgerTransactionListOptions{CategoryID: &f.rent}, []string{"flat", "gas", "split"}},
		{"leaf category", LedgerTransactionListOptions{CategoryID: &f.warm}, []string{"gas"}},
		{"main category of a split", LedgerTransactionListOptions{CategoryID: &f.eat}, []string{"split"}},
		{"unknown category", LedgerTransactionListOptions{CategoryID: new(uuid.New())}, nil},
		{"uncategorized without transfers", LedgerTransactionListOptions{Uncategorized: true}, []string{"noted", "salary"}},
		{"needs review", LedgerTransactionListOptions{ReviewStatus: LedgerTransactionReviewNeedsReview}, []string{"gas", "noted", "salary"}},
		{"confirmed", LedgerTransactionListOptions{ReviewStatus: LedgerTransactionReviewConfirmed}, []string{"flat", "house", "split", "transfer"}},
		{"from, inclusive", LedgerTransactionListOptions{DateFrom: "2026-03-05"}, []string{"flat", "gas"}},
		{"to, inclusive", LedgerTransactionListOptions{DateTo: "2026-03-02"}, []string{"salary", "transfer"}},
		{"one day", LedgerTransactionListOptions{DateFrom: "2026-03-04", DateTo: "2026-03-04"}, []string{"house", "split"}},
		{"range that ends before it starts", LedgerTransactionListOptions{DateFrom: "2026-03-05", DateTo: "2026-03-04"}, nil},
		{"at least, either sign", LedgerTransactionListOptions{MinAbsMinor: new(int64(30_000))}, []string{"flat", "house", "salary"}},
		{"at most, either sign", LedgerTransactionListOptions{MaxAbsMinor: new(int64(10_000))}, []string{"gas", "noted", "split"}},
		{"in", LedgerTransactionListOptions{Direction: LedgerDirectionIn}, []string{"salary", "transfer"}},
		{"out, at least", LedgerTransactionListOptions{Direction: LedgerDirectionOut, MinAbsMinor: new(int64(30_000))}, []string{"flat", "house"}},
		{"counterparty", LedgerTransactionListOptions{Query: "LANDLORD"}, []string{"flat"}},
		{"purpose", LedgerTransactionListOptions{Query: "ouse"}, []string{"house"}},
		{"note", LedgerTransactionListOptions{Query: "cake"}, []string{"noted"}},
		{"no match", LedgerTransactionListOptions{Query: "zzz"}, nil},
		{"accounts", LedgerTransactionListOptions{AccountIDs: []uuid.UUID{f.savings}}, []string{"house", "salary"}},
		{"combined", LedgerTransactionListOptions{
			AccountID: &f.main, CategoryID: &f.living, ReviewStatus: LedgerTransactionReviewConfirmed,
			DateFrom: "2026-03-01", Direction: LedgerDirectionOut, MaxAbsMinor: new(int64(50_000)),
		}, []string{"split"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			page, err := f.s.ListLedgerTransactionsFiltered(t.Context(), testUserID, tt.options)
			if err != nil {
				t.Fatal(err)
			}
			got := purposes(page.Items)
			slices.Sort(got)
			if !slices.Equal(got, tt.want) || page.Total != len(tt.want) {
				t.Errorf("matches = %v (total %d), want %v", got, page.Total, tt.want)
			}
		})
	}
}

func TestLedgerCategorySubtree_SurvivesACycle(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	tree := newLedgerCategoryTree([]LedgerCategory{{ID: a, ParentID: &b}, {ID: b, ParentID: &a}, {ID: c, ParentID: &b}})
	if set := tree.subtree(a); len(set) != 3 {
		t.Errorf("subtree = %v, want all three", set)
	}
	if set := tree.subtree(c); len(set) != 1 {
		t.Errorf("leaf subtree = %v", set)
	}
}

// randomTransactions has many equal dates, amounts and names.
func randomTransactions(rng *rand.Rand, accountID uuid.UUID, n int) []LedgerTransaction {
	names := []string{"Aldi", "aldi", " ALDI ", "Aldi  Sued", "aldi sued", "Zoo", "", "  "}
	statuses := []string{LedgerTransactionReviewNeedsReview, LedgerTransactionReviewConfirmed}
	txns := make([]LedgerTransaction, n)
	for i := range txns {
		txns[i] = LedgerTransaction{
			ID: uuid.New(), AccountID: accountID, Currency: "EUR",
			BookingDate:      fmt.Sprintf("2026-03-%02d", 1+rng.IntN(5)),
			AmountMinor:      (rng.Int64N(7) - 3) * 100,
			CounterpartyName: names[rng.IntN(len(names))],
			ReviewStatus:     statuses[rng.IntN(len(statuses))],
		}
	}
	return txns
}

func TestLedgerTransactionSorts_StableAcrossPages(t *testing.T) {
	_, s := newTestHandler(t)
	accountID := addAccount(t, s, "Main")
	commitTransactions(t, s, accountID, randomTransactions(rand.New(rand.NewPCG(94, 1)), accountID, 60)...)

	name := func(txn LedgerTransaction) string {
		return strings.ToLower(strings.Join(strings.Fields(txn.CounterpartyName), " "))
	}
	newest := func(a, b LedgerTransaction) int {
		return cmp.Or(cmp.Compare(b.BookingDate, a.BookingDate), cmp.Compare(b.ID.String(), a.ID.String()))
	}
	for sort, compare := range map[string]func(a, b LedgerTransaction) int{
		"":                  func(_, _ LedgerTransaction) int { return 0 },
		LedgerSortDate:      func(_, _ LedgerTransaction) int { return 0 },
		LedgerSortDateAsc:   func(a, b LedgerTransaction) int { return cmp.Compare(a.BookingDate, b.BookingDate) },
		LedgerSortAmount:    func(a, b LedgerTransaction) int { return cmp.Compare(absMinor(b.AmountMinor), absMinor(a.AmountMinor)) },
		LedgerSortAmountAsc: func(a, b LedgerTransaction) int { return cmp.Compare(absMinor(a.AmountMinor), absMinor(b.AmountMinor)) },
		LedgerSortCounterparty: func(a, b LedgerTransaction) int {
			if name(a) == "" || name(b) == "" {
				return cmp.Compare(min(1, len(name(b))), min(1, len(name(a))))
			}
			return cmp.Compare(name(a), name(b))
		},
	} {
		t.Run(cmp.Or(sort, "none"), func(t *testing.T) {
			options := LedgerTransactionListOptions{ReviewStatus: LedgerTransactionReviewConfirmed, Sort: sort}
			var paged []LedgerTransaction
			for {
				options.Page = httputil.PageRequest{Limit: 7, Offset: len(paged)}
				page, err := s.ListLedgerTransactionsFiltered(t.Context(), testUserID, options)
				if err != nil {
					t.Fatal(err)
				}
				paged = append(paged, page.Items...)
				if len(page.Items) == 0 {
					if len(paged) != page.Total {
						t.Fatalf("paged %d of %d matches", len(paged), page.Total)
					}
					break
				}
			}
			seen := map[uuid.UUID]bool{}
			for i, txn := range paged {
				if seen[txn.ID] || txn.ReviewStatus != LedgerTransactionReviewConfirmed {
					t.Fatalf("row %d is a repeat or does not match", i)
				}
				seen[txn.ID] = true
				if i > 0 && cmp.Or(compare(paged[i-1], txn), newest(paged[i-1], txn)) >= 0 {
					t.Fatalf("rows %d and %d are out of order: %+v, %+v", i-1, i, paged[i-1], txn)
				}
			}
		})
	}
}

func TestLedgerAccountPageBalance_WithFilter(t *testing.T) {
	_, s := newTestHandler(t)
	accountID := addAccount(t, s, "Main")
	commitTransactions(t, s, accountID, randomTransactions(rand.New(rand.NewPCG(94, 2)), accountID, 40)...)
	putSnapshot(t, s, accountID, "2026-03-03", 50_000, "dkb.csv")
	list := func(options LedgerTransactionListOptions) LedgerAccountTransactionPage {
		t.Helper()
		page, err := s.ListLedgerAccountTransactionsPage(t.Context(), testUserID, accountID, options)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}

	all := list(LedgerTransactionListOptions{Page: httputil.PageRequest{All: true}})
	before, after := map[uuid.UUID]int64{}, map[uuid.UUID]int64{}
	running := all.Balance.CurrentMinor
	for _, txn := range all.Items {
		after[txn.ID] = running
		running -= txn.AmountMinor
		before[txn.ID] = running
	}

	filter := LedgerTransactionListOptions{ReviewStatus: LedgerTransactionReviewConfirmed}
	for pages := 0; ; pages++ {
		filter.Page = httputil.PageRequest{Limit: 6, Offset: pages * 6}
		page := list(filter)
		if page.Balance == nil || *page.Balance != *all.Balance {
			t.Fatalf("a filter changed the account balance: %+v, want %+v", page.Balance, all.Balance)
		}
		if len(page.Items) == 0 {
			if page.PageBalance != nil || pages < 2 {
				t.Fatalf("page balance past the end = %+v after %d pages", page.PageBalance, pages)
			}
			break
		}
		want := LedgerPageBalance{ClosingMinor: after[page.Items[0].ID], OpeningMinor: before[page.Items[len(page.Items)-1].ID]}
		if page.PageBalance == nil || *page.PageBalance != want {
			t.Fatalf("page %d balance = %+v, want %+v", pages, page.PageBalance, want)
		}
	}

	for _, sort := range []string{LedgerSortDateAsc, LedgerSortAmount, LedgerSortAmountAsc, LedgerSortCounterparty} {
		if page := list(LedgerTransactionListOptions{Sort: sort}); page.PageBalance != nil || page.Balance == nil || page.Total != 40 {
			t.Errorf("%s: page balance = %+v, balance = %+v, total = %d", sort, page.PageBalance, page.Balance, page.Total)
		}
	}
	if page := list(LedgerTransactionListOptions{Sort: LedgerSortDate}); page.PageBalance == nil {
		t.Error("the default order named explicitly has no page balance")
	}
}

func TestLedgerAllTransactions_ListsOrphans(t *testing.T) {
	f := newListFixture(t)
	orphan := LedgerTransaction{ID: uuid.New(), AccountID: uuid.New(), BookingDate: "2026-04-01", AmountMinor: -100, Currency: "EUR", Purpose: "orphan"}
	if err := f.s.e.Update(func(txn *badger.Txn) error { return storage.SetJSON(txn, ledTxnKey(testUserID, orphan.ID), orphan) }); err != nil {
		t.Fatal(err)
	}
	if page := listAllTransactions(t, f.mux, "?q=orphan"); len(page.Items) != 1 || page.Items[0].ID != orphan.ID {
		t.Fatalf("filtered = %v", purposes(page.Items))
	}
	if page := listAllTransactions(t, f.mux, ""); page.Total != 8 || page.Items[0].ID != orphan.ID {
		t.Fatalf("unfiltered = %v", purposes(page.Items))
	}
}

func TestLedgerTransactionLists_FilterParameters(t *testing.T) {
	f := newListFixture(t)
	account := "/api/v1/ledger/accounts/" + f.main.String() + "/transactions"
	const all = "/api/v1/ledger/transactions"
	for _, tt := range []struct {
		path  string
		query url.Values
		want  []string
	}{
		{account, url.Values{"categoryId": {f.living.String()}}, []string{"flat", "gas", "split"}},
		{account, url.Values{"uncategorized": {"true"}}, []string{"noted"}},
		{account, url.Values{"uncategorized": {"false"}}, []string{"flat", "gas", "split", "noted", "transfer"}},
		{account, url.Values{"sort": {"amount"}, "direction": {"out"}}, []string{"flat", "gas", "split", "noted"}},
		{account, url.Values{"q": {" cake "}}, []string{"noted"}},
		{all, url.Values{"reviewStatus": {"needsReview"}}, []string{"gas", "noted", "salary"}},
		{all, url.Values{"dateFrom": {"2026-03-02"}, "dateTo": {"2026-03-03"}}, []string{"noted", "transfer"}},
		{all, url.Values{"minAmount": {"20000"}, "maxAmount": {"80000"}, "sort": {"amount_asc"}}, []string{"transfer", "house", "flat"}},
		{all, url.Values{"accountId": {f.savings.String()}, "sort": {"date_asc"}}, []string{"salary", "house"}},
		{all, url.Values{"sort": {"counterparty"}, "limit": {"2"}, "offset": {"1"}}, []string{"salary", "house"}},
		{all, url.Values{"categoryId": {uuid.NewString()}}, []string{}},
	} {
		rec := httptest.NewRecorder()
		f.mux.ServeHTTP(rec, httptest.NewRequest("GET", tt.path+"?"+tt.query.Encode(), nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%v = %d %s", tt.query, rec.Code, rec.Body.String())
			continue
		}
		page := decodeJSON[ledgerListPage](t, rec)
		if page.Items == nil || !slices.Equal(purposes(page.Items), tt.want) {
			t.Errorf("%v = %v, want %v", tt.query, purposes(page.Items), tt.want)
		}
	}

	for _, path := range []string{account, all} {
		for name, values := range map[string][]string{
			"categoryId":    {"nope"},
			"uncategorized": {"maybe"},
			"reviewStatus":  {"open"},
			"dateFrom":      {"01.03.2026", "2026-02-30"},
			"dateTo":        {"2026-3-1"},
			"minAmount":     {"-1", "1.5", "99999999999999999999"},
			"maxAmount":     {"abc"},
			"direction":     {"up"},
			"sort":          {"name"},
		} {
			for _, value := range values {
				rec := httptest.NewRecorder()
				f.mux.ServeHTTP(rec, httptest.NewRequest("GET", path+"?"+url.Values{name: {value}}.Encode(), nil))
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid "+name) {
					t.Errorf("%s %s=%s: %d %s", path, name, value, rec.Code, rec.Body.String())
				}
			}
		}
	}
}
