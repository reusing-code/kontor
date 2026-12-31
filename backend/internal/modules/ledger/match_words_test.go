package ledger

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/mcptool"
	"github.com/reusing-code/kontor/backend/internal/mcptool/mcptooltest"
)

func requireCategory(t *testing.T, s *testStores, id uuid.UUID, category *uuid.UUID, source, status string) {
	t.Helper()
	got, err := s.GetLedgerTransaction(t.Context(), testUserID, id)
	if err != nil {
		t.Fatal(err)
	}
	same := got.CategoryID == nil && category == nil || got.CategoryID != nil && category != nil && *got.CategoryID == *category
	if !same || got.CategorizationSource != source || got.ReviewStatus != status {
		t.Fatalf("transaction %s: category %v source %q status %q, want %v %q %q", got.CounterpartyName, got.CategoryID, got.CategorizationSource, got.ReviewStatus, category, source, status)
	}
}

func serve(t *testing.T, mux http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, jsonBody(body)))
	return rec
}

func TestMatchWords_ReappliedAfterCategoryUpdateWithoutLLM(t *testing.T) {
	h, s := newTestHandler(t)
	mux := newMux(h)
	account, savings := addAccount(t, s, "Main"), addAccount(t, s, "Savings")
	cat := addCategoryWith(t, s, "Groceries", nil)

	open := openTxn(account, "2026-04-01", "REWE Markt", "", -1000)
	unrelated := openTxn(account, "2026-04-01", "Bakery", "", -300)
	reviewed := openTxn(account, "2026-04-02", "REWE City", "", -2000)
	reviewed.ReviewStatus = LedgerTransactionReviewConfirmed
	transfer := openTxn(account, "2026-04-03", "REWE Transfer", "", -5000)
	partner := openTxn(savings, "2026-04-03", "REWE Transfer", "", 5000)
	commitTransactions(t, s, account, open, unrelated, reviewed, transfer)
	commitTransactions(t, s, savings, partner)
	if _, err := s.LinkLedgerTransfer(t.Context(), testUserID, transfer.ID, LedgerTransferLinkInput{PairedTransactionID: partner.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutLedgerCategorySuggestions(t.Context(), testUserID, []LedgerCategorySuggestion{{TransactionID: open.ID, CategoryID: &cat}}); err != nil {
		t.Fatal(err)
	}

	rec := serve(t, mux, "PUT", "/api/v1/ledger/categories/"+cat.String(), map[string]any{"name": "Groceries", "matchWords": []string{"rewe"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %s", rec.Code, rec.Body.String())
	}

	requireCategory(t, s, open.ID, &cat, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)
	requireCategory(t, s, unrelated.ID, nil, LedgerCategorizationNone, LedgerTransactionReviewNeedsReview)
	requireCategory(t, s, reviewed.ID, nil, LedgerCategorizationNone, LedgerTransactionReviewConfirmed)
	requireCategory(t, s, transfer.ID, nil, LedgerCategorizationManual, LedgerTransactionReviewConfirmed)
	if n := keysWith(t, s, "/sug/"); n != 0 {
		t.Fatalf("%d suggestions left", n)
	}

	// removing the match word uncategorizes nothing
	serve(t, mux, "PUT", "/api/v1/ledger/categories/"+cat.String(), map[string]any{"name": "Groceries", "matchWords": []string{}})
	requireCategory(t, s, open.ID, &cat, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)
}

func TestMatchWords_ReappliedAfterCreateAndReview(t *testing.T) {
	h, s := newTestHandler(t)
	mux := newMux(h)
	account := addAccount(t, s, "Main")
	bakery := openTxn(account, "2026-04-01", "Bakery North", "", -300)
	rewe1, rewe2 := openTxn(account, "2026-04-02", "REWE One", "", -100), openTxn(account, "2026-04-03", "REWE Two", "", -200)
	cinema1, cinema2 := openTxn(account, "2026-04-04", "Cinema One", "", -900), openTxn(account, "2026-04-05", "Cinema Two", "", -900)
	gym1, gym2 := openTxn(account, "2026-04-06", "Gym One", "", -900), openTxn(account, "2026-04-07", "Gym Two", "", -900)
	commitTransactions(t, s, account, bakery, rewe1, rewe2, cinema1, cinema2, gym1, gym2)

	rec := serve(t, mux, "POST", "/api/v1/ledger/categories", map[string]any{"name": "Bakery", "matchWords": []string{"bakery"}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[LedgerCategory](t, rec)
	requireCategory(t, s, bakery.ID, &created.ID, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)

	food := addCategoryWith(t, s, "Food", nil)
	if rec := serve(t, mux, "POST", "/api/v1/ledger/transactions/"+rewe1.ID.String()+"/review", map[string]any{"categoryId": food, "addMatchWords": []string{"rewe"}}); rec.Code != http.StatusOK {
		t.Fatalf("review = %d %s", rec.Code, rec.Body.String())
	}
	requireCategory(t, s, rewe1.ID, &food, LedgerCategorizationManual, LedgerTransactionReviewConfirmed)
	requireCategory(t, s, rewe2.ID, &food, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)

	fun := addCategoryWith(t, s, "Fun", nil)
	if rec := serve(t, mux, "POST", "/api/v1/ledger/transactions/review-batch", map[string]any{"items": []map[string]any{{"transactionId": cinema1.ID, "categoryId": fun, "addMatchWords": []string{"cinema"}}}}); rec.Code != http.StatusOK {
		t.Fatalf("batch review = %d %s", rec.Code, rec.Body.String())
	}
	requireCategory(t, s, cinema2.ID, &fun, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)

	rec = serve(t, mux, "POST", "/api/v1/ledger/transactions/"+gym1.ID.String()+"/review", map[string]any{"newCategory": map[string]any{"name": "Gym", "matchWords": []string{"gym"}}})
	if rec.Code != http.StatusOK {
		t.Fatalf("review with a new category = %d %s", rec.Code, rec.Body.String())
	}
	gym := decodeJSON[ledgerReviewResponse](t, rec).Category.ID
	requireCategory(t, s, gym2.ID, &gym, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)
}

func TestMatchWords_ReappliedAfterImportWithoutLLM(t *testing.T) {
	h, s := newTestHandler(t)
	account := addAccount(t, s, "Main")
	open := openTxn(account, "2026-04-01", "REWE", "", -1000)
	commitTransactions(t, s, account, open)
	cat := addCategoryWith(t, s, "Food", nil, "rewe")

	h.afterImport(testUserID)
	requireCategory(t, s, open.ID, &cat, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)
}

func TestMatchWords_ReappliedByAgentAndDraft(t *testing.T) {
	e := newLedgerToolEnv(t)
	account := e.account(t, testUserID, "Main", "")
	unreviewed := func(name string) uuid.UUID {
		return e.txn(t, testUserID, account, func(x *LedgerTransaction) {
			x.CounterpartyName, x.ReviewStatus = name, LedgerTransactionReviewNeedsReview
		})
	}
	rewe, gym := unreviewed("REWE"), unreviewed("Gym")
	cat := e.category(t, testUserID, "Food", nil)

	res, text := mcptooltest.Call(t, e.Connect(t, testUserID, mcptool.ScopeCategorize), "update_ledger_category", map[string]any{"categoryId": cat.String(), "addMatchWords": []string{"rewe"}})
	if res.IsError {
		t.Fatal(text)
	}
	if out := mcptooltest.Decode[updateCategoryOut](t, res); out.RuleMatched != 1 || out.Name != "Food" {
		t.Fatalf("out = %+v", out)
	}
	requireCategory(t, e.s, rewe, &cat, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)

	id := uuid.New()
	input, _ := json.Marshal(LedgerCategoryInput{Name: "Sports", MatchWords: []string{"gym"}})
	if _, err := e.mod.createCategoryFromDraft(t.Context(), testUserID, drafts.CreateRequest{EntityID: id, Input: input}); err != nil {
		t.Fatal(err)
	}
	requireCategory(t, e.s, gym, &id, LedgerCategorizationKeyword, LedgerTransactionReviewNeedsReview)
}

func TestReapplyLedgerMatchWords_MoreThanOneChunk(t *testing.T) {
	_, s := newTestHandler(t)
	account := addAccount(t, s, "Main")
	n := ledgerCommitChunk + 20
	txns := make([]LedgerTransaction, n)
	for i := range txns {
		txns[i] = openTxn(account, "2026-04-01", fmt.Sprintf("REWE %d", i), "", -100)
	}
	commitTransactions(t, s, account, txns...)
	addCategoryWith(t, s, "Food", nil, "rewe")

	if matched, err := s.ReapplyLedgerMatchWords(t.Context(), testUserID); err != nil || matched != n {
		t.Fatalf("matched = %d, %v; want %d", matched, err, n)
	}
	if matched, err := s.ReapplyLedgerMatchWords(t.Context(), testUserID); err != nil || matched != 0 {
		t.Fatalf("second run matched = %d, %v", matched, err)
	}
}
