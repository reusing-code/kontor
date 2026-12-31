package ledger

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/modules/contracts"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func dkbCSVWithBalanceAndRows(balance string, rows ...string) string {
	return strings.Replace(dkbCSVWithRows(rows...), `"Kontostand vom DD.MM.YYYY:";"111.111,11 €"`, balance, 1)
}

func TestUndoLedgerImport(t *testing.T) {
	h, s := newTestHandler(t)
	mux := newMux(h)
	ctx := t.Context()
	main, savings := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890"), addAccount(t, s, "Savings")
	category := addCategoryWith(t, s, "Food", nil)
	svc := h.ledgerImport

	kept := importCSV(t, svc, "march.csv", dkbCSVWithBalanceAndRows(`"Kontostand vom 31.03.2026:";"100,00 €"`, dkbRow("31.03.26", "Kept", "-1,00")))
	csv := dkbCSVWithBalanceAndRows(`"Kontostand vom 30.04.2026:";"40,00 €"`,
		dkbRow("01.04.26", "Reviewed", "-10,00"), dkbRow("02.04.26", "Split", "-20,00"), dkbRow("03.04.26", "Gym", "-30,00"),
		dkbRow("04.04.26", "Me", "-50,00"), dkbRow("05.04.26", "Open", "-5,00"), dkbRow("06.04.26", "Deleted", "-6,00"))
	wrong := importCSV(t, svc, "april.csv", csv)
	partner := openTxn(savings, "2026-04-04", "Me", "", 5000)
	commitTransactions(t, s, savings, partner)

	if _, err := s.ReviewLedgerTransaction(ctx, testUserID, transactionNamed(t, s, main, "Reviewed").ID, LedgerTransactionReviewInput{CategoryID: &category}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetLedgerTransactionSplits(ctx, testUserID, transactionNamed(t, s, main, "Split").ID, []LedgerTransactionSplit{{CategoryID: &category, AmountMinor: -500}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	contract := contracts.Contract{ID: uuid.New(), CategoryID: uuid.New(), Name: "Gym", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateContract(ctx, testUserID, contract); err != nil {
		t.Fatal(err)
	}
	gym := transactionNamed(t, s, main, "Gym")
	if _, _, err := s.AddLedgerTransactionReference(ctx, testUserID, gym.ID, LedgerTransactionReference{Type: LedgerReferenceContract, TargetID: contract.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkLedgerTransfer(ctx, testUserID, transactionNamed(t, s, main, "Me").ID, LedgerTransferLinkInput{PairedTransactionID: partner.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLedgerTransaction(ctx, testUserID, transactionNamed(t, s, main, "Deleted").ID); err != nil {
		t.Fatal(err)
	}

	path := "/api/v1/ledger/imports/" + wrong.BatchID.String()
	rec := serve(t, mux, "GET", path+"/delete-summary", nil)
	want := `{"transactions":5,"references":1,"transfers":1,"emailOrders":0,"reviewed":2,"split":1}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("summary = %d %s, want %s", rec.Code, rec.Body.String(), want)
	}
	if rec := serve(t, mux, "DELETE", path, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("undo = %d %s", rec.Code, rec.Body.String())
	}

	if left, _ := s.ListLedgerTransactions(ctx, testUserID, main); len(left) != 1 || left[0].CounterpartyName != "Kept" {
		t.Fatalf("left = %+v", left)
	}
	if n := keysWith(t, s, wrong.BatchID.String()); n != 0 {
		t.Fatalf("%d keys of the batch left", n)
	}
	if p, _ := s.GetLedgerTransaction(ctx, testUserID, partner.ID); p.TransferPairTransactionID != nil || p.ReviewStatus != LedgerTransactionReviewNeedsReview {
		t.Fatalf("partner = %+v", p)
	}
	if c, _ := s.GetContract(ctx, testUserID, contract.ID); slices.Contains(c.LinkedTransactionIDs, gym.ID) {
		t.Fatalf("contract still links the transaction: %v", c.LinkedTransactionIDs)
	}
	if b, err := s.GetLedgerAccountBalance(ctx, testUserID, main); err != nil || b == nil || b.AsOf != "2026-03-31" || b.CurrentMinor != 10000 {
		t.Fatalf("balance = %+v, %v; want the one of the earlier file", b, err)
	}
	if _, err := s.GetLedgerImport(ctx, testUserID, kept.BatchID); err != nil {
		t.Fatalf("the other batch: %v", err)
	}

	// the row that was deleted on its own stays deleted
	preview := previewCSV(t, svc, "april.csv", csv)
	if preview.NewRows != 5 || preview.DuplicateRows != 1 {
		t.Fatalf("preview new/dup = %d/%d", preview.NewRows, preview.DuplicateRows)
	}
	if again := importCSV(t, svc, "april.csv", csv); again.ImportedRows != 5 {
		t.Fatalf("re-import = %+v", again)
	}

	for path, code := range map[string]int{path: http.StatusNotFound, "/api/v1/ledger/imports/nope": http.StatusBadRequest} {
		if rec := serve(t, mux, "DELETE", path, nil); rec.Code != code {
			t.Fatalf("DELETE %s = %d, want %d", path, rec.Code, code)
		}
		if rec := serve(t, mux, "GET", path+"/delete-summary", nil); rec.Code != code {
			t.Fatalf("GET %s/delete-summary = %d, want %d", path, rec.Code, code)
		}
	}
}

func TestUndoLedgerImport_KeepsTheBalanceOfALaterImport(t *testing.T) {
	_, s := newTestHandler(t)
	account := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	day := func(amount string) string { return `"Kontostand vom 30.04.2026:";"` + amount + ` €"` }
	first := importCSV(t, svc, "a.csv", dkbCSVWithBalanceAndRows(day("40,00"), dkbRow("01.04.26", "A", "-1,00")))
	importCSV(t, svc, "b.csv", dkbCSVWithBalanceAndRows(day("39,00"), dkbRow("02.04.26", "B", "-1,00")))
	if err := s.UndoLedgerImport(t.Context(), testUserID, first.BatchID); err != nil {
		t.Fatal(err)
	}
	if snapshots, _ := s.ListLedgerBalanceSnapshots(t.Context(), testUserID, account); len(snapshots) != 1 || snapshots[0].AmountMinor != 3900 {
		t.Fatalf("snapshots = %+v", snapshots)
	}
}

func TestUndoLedgerImport_ContinuesAfterAnInterruption(t *testing.T) {
	_, s := newTestHandler(t)
	batch, txns := newBatch(addAccount(t, s, "Main"), deleteAccountChunk+50)
	if _, err := s.CommitLedgerImport(t.Context(), testUserID, batch, txns); err != nil {
		t.Fatal(err)
	}
	// an index entry whose transaction is gone must not stop or repeat the undo
	if err := s.e.Update(func(txn *badger.Txn) error { return txn.Set(idxLedImpTxnKey(testUserID, batch.ID, uuid.New()), nil) }); err != nil {
		t.Fatal(err)
	}

	if err := s.UndoLedgerImport(afterFirstChunk(t, interrupt), testUserID, batch.ID); !errors.Is(err, interrupt()) {
		t.Fatalf("interrupted undo = %v", err)
	}
	stored, err := s.GetLedgerImport(t.Context(), testUserID, batch.ID)
	if left := keysWith(t, s, "/idx/imp_txn/"); err != nil || stored.Status != ImportStatusUndoing || left != 51 {
		t.Fatalf("interrupted: %+v, %v, %d rows left", stored, err, left)
	}
	if err := s.CheckLedgerFileNew(t.Context(), testUserID, batch.FileSHA256); !errors.Is(err, ErrLedgerImportIncomplete) {
		t.Fatalf("the file of a half undone import = %v", err)
	}
	if err := s.UndoLedgerImport(t.Context(), testUserID, batch.ID); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"/txn/", "/idx/", "/imp/"} {
		if n := keysWith(t, s, sub); n != 0 {
			t.Fatalf("%d keys with %s left", n, sub)
		}
	}
}

func TestUndoLedgerImport_StopsARunningImport(t *testing.T) {
	setCommitChunk(t, 1)
	_, s := newTestHandler(t)
	account := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	preview := previewCSV(t, svc, "dkb.csv", dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00"), dkbRow("05.04.26", "C", "-3,00")))
	req := CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID}
	undo := func() error {
		batches, _ := s.ListLedgerImports(t.Context(), testUserID)
		return s.UndoLedgerImport(t.Context(), testUserID, batches[0].ID)
	}

	if _, err := svc.Commit(afterFirstChunk(t, undo), req); !errors.Is(err, ErrLedgerImportUndone) {
		t.Fatalf("undone import = %v", err)
	}
	for _, sub := range []string{"/txn/", "/idx/acc_txn/", "/idx/imp_txn/", "/idx/txn_fp/", "/idx/file_hash/", "/imp/"} {
		if n := keysWith(t, s, sub); n != 0 {
			t.Fatalf("%d keys with %s left", n, sub)
		}
	}
	// the preview is still there and starts a new import
	if result, err := svc.Commit(t.Context(), req); err != nil || result.ImportedRows != 3 {
		t.Fatalf("commit after the undo = %+v, %v", result, err)
	}
	if txns, _ := s.ListLedgerTransactions(t.Context(), testUserID, account); len(txns) != 3 {
		t.Fatalf("%d transactions", len(txns))
	}
}

func TestUndoLedgerImport_RefusesAResumeWhileItRuns(t *testing.T) {
	setCommitChunk(t, deleteAccountChunk+1)
	_, s := newTestHandler(t)
	batch, txns := newBatch(addAccount(t, s, "Main"), deleteAccountChunk+2)
	if _, err := s.CommitLedgerImportWithBalance(afterFirstChunk(t, interrupt), testUserID, batch, txns, nil); !errors.Is(err, interrupt()) {
		t.Fatalf("interrupted import = %v", err)
	}
	err := s.UndoLedgerImport(afterFirstChunk(t, func() error {
		if _, err := s.CommitLedgerImportWithBalance(t.Context(), testUserID, batch, txns, nil); !errors.Is(err, ErrLedgerImportUndone) {
			t.Errorf("resume during the undo = %v", err)
		}
		return nil
	}), testUserID, batch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := keysWith(t, s, "/txn/") + keysWith(t, s, "/idx/") + keysWith(t, s, "/imp/"); n != 0 {
		t.Fatalf("%d keys left", n)
	}
}

func TestUndoLedgerImport_BankSync(t *testing.T) {
	f := newSyncStoreFixture(t)
	csv := f.csv(t, "2026-11-01", -1000)
	absorbed, stored := f.api("2026-11-01", -1000), f.api("2026-11-02", -2000)
	syncBatch := uuid.New()
	f.sync(t, syncBatch, absorbed, stored)

	if err := f.UndoLedgerImport(t.Context(), testUserID, syncBatch); !errors.Is(err, ErrLedgerImportBankSync) {
		t.Fatalf("undo of a sync = %v", err)
	}
	if _, err := f.GetLedgerTransaction(t.Context(), testUserID, stored.ID); err != nil {
		t.Fatal(err)
	}
	h := &Handler{store: f.Store, logger: testLogger()}
	if rec := serve(t, newMux(h), "DELETE", "/api/v1/ledger/imports/"+syncBatch.String(), nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"bank_sync_batch"`) {
		t.Fatalf("handler = %d %s", rec.Code, rec.Body.String())
	}

	// undoing the CSV import frees the API row it had absorbed
	if err := f.UndoLedgerImport(t.Context(), testUserID, csv.ImportBatchID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetLedgerTransaction(t.Context(), testUserID, csv.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("CSV row = %v", err)
	}
	if res := f.sync(t, uuid.New(), absorbed, stored); res.Imported != 1 || res.Duplicates != 1 {
		t.Fatalf("next sync = %+v", res)
	}
}
