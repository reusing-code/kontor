package ledger

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/modules/contracts"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func previewCSV(t *testing.T, svc *ImportService, name, csv string) *PreviewResult {
	t.Helper()
	preview, err := svc.Preview(t.Context(), PreviewRequest{File: strings.NewReader(csv), Filename: name, SourceType: SourceDKBCSV, UserID: testUserID})
	if err != nil {
		t.Fatalf("preview %s: %v", name, err)
	}
	return preview
}

func importCSV(t *testing.T, svc *ImportService, name, csv string) *CommitResult {
	t.Helper()
	preview := previewCSV(t, svc, name, csv)
	result, err := svc.Commit(t.Context(), CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID})
	if err != nil {
		t.Fatalf("commit %s: %v", name, err)
	}
	return result
}

func dkbRow(date, name string, amount string) string {
	return `"` + date + `";"` + date + `";"Gebucht";"Fred";"` + name + `";"Text";"Ausgang";"DE11222233334444555566";"` + amount + `";"";"";""`
}

func requireTransactionGone(t *testing.T, s *testStores, id uuid.UUID) {
	t.Helper()
	if _, err := s.GetLedgerTransaction(t.Context(), testUserID, id); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("transaction %s: %v, want not found", id, err)
	}
	// txn, acc_txn, imp_txn, sug and xabs keys all end in "/" + ID
	if n := keysWith(t, s, "/"+id.String()); n != 0 {
		t.Fatalf("%d keys of transaction %s left", n, id)
	}
}

func TestDeleteLedgerTransaction_RemovesEverythingThatPointsAtIt(t *testing.T) {
	_, s := newTestHandler(t)
	ctx := t.Context()
	main, savings := addAccount(t, s, "Main"), addAccount(t, s, "Savings")
	now := time.Now().UTC()

	referenced := openTxn(main, "2026-04-01", "Gym", "", -1000)
	transfer := openTxn(main, "2026-04-02", "Me", "", -5000)
	ordered := openTxn(main, "2026-04-03", "Shop", "", -2500)
	kept := openTxn(main, "2026-04-04", "Kept", "", -100)
	partner := openTxn(savings, "2026-04-02", "Me", "", 5000)
	commitTransactions(t, s, main, referenced, transfer, ordered, kept)
	commitTransactions(t, s, savings, partner)

	contract := contracts.Contract{ID: uuid.New(), CategoryID: uuid.New(), Name: "Gym", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateContract(ctx, testUserID, contract); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddLedgerTransactionReference(ctx, testUserID, referenced.ID, LedgerTransactionReference{Type: LedgerReferenceContract, TargetID: contract.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutLedgerCategorySuggestions(ctx, testUserID, []LedgerCategorySuggestion{{TransactionID: referenced.ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLedgerTransfer(ctx, testUserID, transfer.ID, LedgerTransferLinkInput{PairedTransactionID: partner.ID}); err != nil {
		t.Fatal(err)
	}
	order := LedgerEmailOrder{ID: uuid.New(), EmailAccountID: uuid.New(), OrderDate: "2026-04-03", TotalMinor: 2500, Currency: "EUR", MatchStatus: LedgerEmailOrderStatusUnmatched, CreatedAt: now, UpdatedAt: now}
	if err := s.CreateLedgerEmailOrder(ctx, testUserID, order); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLedgerEmailOrder(ctx, testUserID, order.ID, LedgerEmailOrderLinkInput{TransactionIDs: []uuid.UUID{ordered.ID}}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []uuid.UUID{referenced.ID, transfer.ID, ordered.ID} {
		if err := s.DeleteLedgerTransaction(ctx, testUserID, id); err != nil {
			t.Fatalf("DeleteLedgerTransaction: %v", err)
		}
		requireTransactionGone(t, s, id)
	}

	if c, _ := s.GetContract(ctx, testUserID, contract.ID); slices.Contains(c.LinkedTransactionIDs, referenced.ID) {
		t.Fatalf("contract still links the transaction: %v", c.LinkedTransactionIDs)
	}
	if p, _ := s.GetLedgerTransaction(ctx, testUserID, partner.ID); p.TransferPairTransactionID != nil || p.SpecialCategory != "" || p.ReviewStatus != LedgerTransactionReviewNeedsReview {
		t.Fatalf("partner = %+v", p)
	}
	if o, _ := s.GetLedgerEmailOrder(ctx, testUserID, order.ID); len(o.LinkedTransactionIDs) != 0 || o.MatchStatus != LedgerEmailOrderStatusUnmatched {
		t.Fatalf("order = %+v", o)
	}
	if left, _ := s.ListLedgerTransactions(ctx, testUserID, main); len(left) != 1 || left[0].ID != kept.ID {
		t.Fatalf("left = %+v", left)
	}
	if err := s.DeleteLedgerTransaction(ctx, testUserID, transfer.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDeleteLedgerTransaction_StaysDeletedAcrossCSVImports(t *testing.T) {
	_, s := newTestHandler(t)
	addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	coffee, bread, milk := dkbRow("08.04.26", "Cafe", "-3,50"), dkbRow("07.04.26", "Bakery", "-2,00"), dkbRow("09.04.26", "Dairy", "-1,00")
	first := importCSV(t, svc, "first.csv", dkbCSVWithRows(coffee, bread))

	txns, err := s.ListLedgerTransactions(t.Context(), testUserID, first.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(txns, func(x LedgerTransaction) bool { return x.CounterpartyName == "Cafe" })
	if err := s.DeleteLedgerTransaction(t.Context(), testUserID, txns[i].ID); err != nil {
		t.Fatal(err)
	}

	overlap := dkbCSVWithRows(coffee, bread, milk)
	if preview := previewCSV(t, svc, "second.csv", overlap); preview.NewRows != 1 || preview.DuplicateRows != 2 || !preview.Transactions[0].IsDuplicate {
		t.Fatalf("preview new/dup = %d/%d", preview.NewRows, preview.DuplicateRows)
	}
	if second := importCSV(t, svc, "second.csv", overlap); second.ImportedRows != 1 || second.DuplicateRows != 2 {
		t.Fatalf("commit = %+v", second)
	}
	batch, err := s.GetLedgerImportByFileHash(t.Context(), testUserID, mustBatch(t, s, first.BatchID).FileSHA256)
	if err != nil || batch.ImportedRows != 2 {
		t.Fatalf("the first batch keeps its history: %+v, %v", batch, err)
	}
}

func mustBatch(t *testing.T, s *testStores, id uuid.UUID) LedgerImportBatch {
	t.Helper()
	batches, err := s.ListLedgerImports(t.Context(), testUserID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(batches, func(b LedgerImportBatch) bool { return b.ID == id })
	if i < 0 {
		t.Fatalf("batch %s not found", id)
	}
	return batches[i]
}

func TestDeleteLedgerTransaction_StaysDeletedAcrossSyncs(t *testing.T) {
	f := newSyncStoreFixture(t)
	csv := f.csv(t, "2026-11-01", -1000)
	absorbed, stored := f.api("2026-11-01", -1000), f.api("2026-11-02", -2000)
	if res := f.sync(t, uuid.New(), absorbed, stored); res.Imported != 1 || res.CrossSourceDuplicates != 1 {
		t.Fatalf("first sync = %+v", res)
	}
	for _, id := range []uuid.UUID{csv.ID, stored.ID} {
		if err := f.DeleteLedgerTransaction(t.Context(), testUserID, id); err != nil {
			t.Fatal(err)
		}
		requireTransactionGone(t, f.testStores, id)
	}

	// another CSV row on the day of the deleted ones is still a free candidate
	other := f.csv(t, "2026-11-02", -7000)
	later := f.api("2026-11-01", -7000)
	if res := f.sync(t, uuid.New(), absorbed, stored, later); res.Imported != 0 || res.Duplicates != 2 || res.CrossSourceDuplicates != 1 {
		t.Fatalf("second sync = %+v", res)
	}
	if got := f.xdup(t, later.Fingerprint); got != other.ID.String() {
		t.Fatalf("absorbed into %q, want %s", got, other.ID)
	}
	if n := keysWith(t, f.testStores, "/txn/"); n != 1 {
		t.Fatalf("%d transactions, want 1", n)
	}
}

func TestDeleteLedgerTransaction_Balance(t *testing.T) {
	_, s := newTestHandler(t)
	account := addAccount(t, s, "Main")
	before := openTxn(account, "2026-04-05", "Before", "", -300)
	after := openTxn(account, "2026-04-20", "After", "", 1000)
	commitTransactions(t, s, account, before, after)
	putSnapshot(t, s, account, "2026-04-01", 5000, "dkb.csv")
	putSnapshot(t, s, account, "2026-04-10", 4700, "dkb.csv")

	balance := func() *LedgerAccountBalance {
		t.Helper()
		b, err := s.GetLedgerAccountBalance(t.Context(), testUserID, account)
		if err != nil || b == nil || b.DriftMinor == nil {
			t.Fatalf("balance = %+v, %v", b, err)
		}
		return b
	}
	if b := balance(); b.CurrentMinor != 5700 || *b.DriftMinor != 0 {
		t.Fatalf("before = %+v", b)
	}
	if err := s.DeleteLedgerTransaction(t.Context(), testUserID, after.ID); err != nil {
		t.Fatal(err)
	}
	if b := balance(); b.CurrentMinor != 4700 || *b.DriftMinor != 0 {
		t.Fatalf("after deleting a row booked after the anchor = %+v", b)
	}
	if err := s.DeleteLedgerTransaction(t.Context(), testUserID, before.ID); err != nil {
		t.Fatal(err)
	}
	if b := balance(); b.CurrentMinor != 4700 || *b.DriftMinor != -300 {
		t.Fatalf("after deleting a row booked before the anchor = %+v, drift %d", b, *b.DriftMinor)
	}
}

func TestDeleteLedgerTransactionHandler(t *testing.T) {
	h, s := newTestHandler(t)
	mux := newMux(h)
	account := addAccount(t, s, "Main")
	id := addTransaction(t, s, account, nil)
	path := "/api/v1/ledger/transactions/" + id.String()

	if rec := serve(t, mux, "DELETE", path, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(t, mux, "DELETE", path, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d", rec.Code)
	}
	if rec := serve(t, mux, "DELETE", "/api/v1/ledger/transactions/nope", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid ID = %d", rec.Code)
	}
}
