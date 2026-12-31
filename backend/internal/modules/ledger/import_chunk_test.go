package ledger

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func setCommitChunk(t *testing.T, n int) {
	t.Helper()
	old := ledgerCommitChunk
	ledgerCommitChunk = n
	t.Cleanup(func() { ledgerCommitChunk = old })
}

// chunkContext runs fn between two chunks: a chunked write asks for the
// context's error before each of them.
type chunkContext struct {
	context.Context
	fn    func() error
	asked int
}

func (c *chunkContext) Err() error {
	c.asked++
	if c.asked == 2 {
		return c.fn()
	}
	return c.Context.Err()
}

func afterFirstChunk(t *testing.T, fn func() error) context.Context {
	t.Helper()
	ctx := &chunkContext{Context: t.Context(), fn: fn}
	t.Cleanup(func() {
		if ctx.asked < 2 {
			t.Error("there was only one chunk")
		}
	})
	return ctx
}

func interrupt() error { return context.Canceled }

func newBatch(account uuid.UUID, rows int) (LedgerImportBatch, []LedgerTransaction) {
	now := time.Now().UTC()
	batch := LedgerImportBatch{
		ID: uuid.New(), AccountID: account, SourceType: string(SourceDKBCSV), Filename: "dkb.csv", FileSHA256: uuid.NewString(),
		Status: ImportStatusCommitted, TotalRows: rows, CreatedAt: now, UpdatedAt: now,
	}
	txns := make([]LedgerTransaction, rows)
	for i := range txns {
		txns[i] = openTxn(account, "2026-04-01", fmt.Sprintf("Shop %d", i), "Some purpose text of a usual length for a card payment", -100)
		txns[i].ImportBatchID = batch.ID
		txns[i].Fingerprint = fmt.Sprintf("%s-%d", batch.ID, i)
	}
	return batch, txns
}

func TestCommitLedgerImport_LargeFile(t *testing.T) {
	const rows = 10_000
	t.Run("does not fit into one badger transaction", func(t *testing.T) {
		setCommitChunk(t, rows)
		s := newTestStore(t)
		batch, txns := newBatch(addAccount(t, s, "Main"), rows)
		if _, err := s.CommitLedgerImport(t.Context(), testUserID, batch, txns); !errors.Is(err, badger.ErrTxnTooBig) {
			t.Fatalf("err = %v, want ErrTxnTooBig (otherwise the chunks are pointless)", err)
		}
	})
	t.Run("is stored in chunks", func(t *testing.T) {
		s := newTestStore(t)
		batch, txns := newBatch(addAccount(t, s, "Main"), rows)
		result, err := s.CommitLedgerImportWithBalance(t.Context(), testUserID, batch, txns, nil)
		if err != nil || result != (LedgerImportCommitResult{ImportedRows: rows}) {
			t.Fatalf("result = %+v, %v", result, err)
		}
		if n := keysWith(t, s, "/idx/imp_txn/"+batch.ID.String()); n != rows {
			t.Fatalf("%d rows in the batch", n)
		}
		stored, err := s.GetLedgerImport(t.Context(), testUserID, batch.ID)
		if err != nil || stored.Status != ImportStatusCommitted || stored.ImportedRows != rows {
			t.Fatalf("batch = %+v, %v", stored, err)
		}
	})
}

// interruptedImport commits a preview and stops after the first chunk.
func interruptedImport(t *testing.T, svc *ImportService, req CommitRequest) {
	t.Helper()
	if _, err := svc.Commit(afterFirstChunk(t, interrupt), req); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted commit = %v", err)
	}
}

func TestImportCommit_ContinuesAfterAnInterruption(t *testing.T) {
	setCommitChunk(t, 2)
	_, s := newTestHandler(t)
	account := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	known := dkbRow("01.04.26", "Known", "-9,00")
	importCSV(t, svc, "first.csv", dkbCSVWithRows(known))

	// the identical rows lie across the border of the chunks
	same := dkbRow("03.04.26", "Coffee", "-3,50")
	csv := strings.Replace(dkbCSVWithRows(known, same, same, dkbRow("04.04.26", "Bakery", "-2,00"), dkbRow("05.04.26", "Dairy", "-1,00")),
		`"Kontostand vom DD.MM.YYYY:";"111.111,11 €"`, `"Kontostand vom 06.04.2026:";"50,00 €"`, 1)
	preview := previewCSV(t, svc, "second.csv", csv)
	req := CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID}
	interruptedImport(t, svc, req)

	batches, _ := s.ListLedgerImports(t.Context(), testUserID)
	if len(batches) != 2 || batches[0].Status != ImportStatusImporting || batches[0].ImportedRows != 1 || batches[0].DuplicateRows != 1 {
		t.Fatalf("after the first chunk = %+v", batches)
	}
	if n := keysWith(t, s, "/bal/"); n != 0 {
		t.Fatalf("the balance came before the last chunk (%d)", n)
	}
	if _, err := svc.Preview(t.Context(), PreviewRequest{File: strings.NewReader(csv), SourceType: SourceDKBCSV, UserID: testUserID}); !errors.Is(err, ErrLedgerImportIncomplete) {
		t.Fatalf("another preview of the file = %v", err)
	}

	result, err := svc.Commit(t.Context(), req)
	if err != nil || result.BatchID != batches[0].ID || result.ImportedRows != 4 || result.DuplicateRows != 1 {
		t.Fatalf("repeated commit = %+v, %v", result, err)
	}
	batches, _ = s.ListLedgerImports(t.Context(), testUserID)
	if len(batches) != 2 || batches[0].Status != ImportStatusCommitted || batches[0].ImportedRows != 4 || batches[0].DuplicateRows != 1 {
		t.Fatalf("finished = %+v", batches)
	}
	if txns, _ := s.ListLedgerTransactions(t.Context(), testUserID, account); len(txns) != 5 {
		t.Fatalf("%d transactions, want 5", len(txns))
	}
	snapshots, _ := s.ListLedgerBalanceSnapshots(t.Context(), testUserID, account)
	if len(snapshots) != 1 || snapshots[0].AmountMinor != 5000 || !snapshots[0].RecordedAt.Equal(batches[0].CreatedAt) {
		t.Fatalf("snapshots = %+v", snapshots)
	}
	if _, err := svc.Preview(t.Context(), PreviewRequest{File: strings.NewReader(csv), SourceType: SourceDKBCSV, UserID: testUserID}); !errors.Is(err, ErrLedgerFileImported) {
		t.Fatalf("preview of the finished file = %v", err)
	}
}

func TestImportCommit_RepeatUsesTheAccountItCreated(t *testing.T) {
	setCommitChunk(t, 1)
	_, s := newTestHandler(t)
	other := addAccount(t, s, "Other")
	svc := NewImportService(s.Store, testLogger())
	preview := previewCSV(t, svc, "dkb.csv", dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00")))
	req := CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID, NewAccount: &LedgerAccountInput{Name: "New", Bank: "DKB", IBAN: preview.IBAN, Currency: "EUR"}}
	interruptedImport(t, svc, req)

	if _, err := svc.Commit(t.Context(), CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID, AccountID: other.String()}); err == nil || !strings.Contains(err.Error(), "another account") {
		t.Fatalf("commit into another account = %v", err)
	}
	result, err := svc.Commit(t.Context(), req)
	if err != nil || result.ImportedRows != 2 {
		t.Fatalf("repeated commit = %+v, %v", result, err)
	}
	if accounts, _ := s.ListLedgerAccounts(t.Context(), testUserID); len(accounts) != 2 {
		t.Fatalf("%d accounts, want 2", len(accounts))
	}
}

func TestImportCommit_ParallelCommitOfOnePreview(t *testing.T) {
	setCommitChunk(t, 1)
	h, s := newTestHandler(t)
	mux := newMux(h)
	addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	preview := previewCSV(t, h.ledgerImport, "dkb.csv", dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00")))
	path := "/api/v1/ledger/imports/" + preview.PreviewID + "/commit"
	ctx := afterFirstChunk(t, func() error {
		if rec := serve(t, mux, "POST", path, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"import_running"`) {
			t.Errorf("parallel commit = %d %s", rec.Code, rec.Body.String())
		}
		return nil
	})
	if result, err := h.ledgerImport.Commit(ctx, CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID}); err != nil || result.ImportedRows != 2 {
		t.Fatalf("commit = %+v, %v", result, err)
	}
}

func TestImportCommit_StopsWhenTheAccountIsDeleted(t *testing.T) {
	setCommitChunk(t, 1)
	_, s := newTestHandler(t)
	account := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	preview := previewCSV(t, svc, "dkb.csv", dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00")))
	ctx := afterFirstChunk(t, func() error { return s.DeleteLedgerAccount(t.Context(), testUserID, account) })
	if _, err := svc.Commit(ctx, CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("commit = %v, want not found", err)
	}
	if n := keysWith(t, s, "/"); n != 0 {
		t.Fatalf("%d keys left", n)
	}
}

// The account delete looks for records of the account and then deletes it. A
// first import or balance that arrives in between must not survive it.
func TestDeleteLedgerAccount_ConflictsWithTheFirstRecordOfTheAccount(t *testing.T) {
	writes := map[string]func(t *testing.T, s *testStores, account uuid.UUID) error{
		"import": func(t *testing.T, s *testStores, account uuid.UUID) error {
			batch, txns := newBatch(account, 1)
			_, err := s.CommitLedgerImportWithBalance(t.Context(), testUserID, batch, txns, nil)
			return err
		},
		"bank sync": func(t *testing.T, s *testStores, account uuid.UUID) error {
			batch, txns := newBatch(account, 1)
			_, err := s.CommitLedgerSync(t.Context(), testUserID, batch, txns)
			return err
		},
		"balance": func(t *testing.T, s *testStores, account uuid.UUID) error {
			return s.PutLedgerBalanceSnapshot(t.Context(), testUserID, LedgerBalanceSnapshot{AccountID: account, AsOf: "2026-04-01", Source: LedgerBalanceSourceManual, RecordedAt: time.Now()})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			_, s := newTestHandler(t)
			account := addAccount(t, s, "Main")
			err := s.e.Update(func(txn *badger.Txn) error {
				ids, err := accountTransactionIDs(txn, testUserID, account, 1)
				if err != nil || len(ids) != 0 {
					return fmt.Errorf("ids = %v, %w", ids, err)
				}
				if err := s.deleteLedgerAccountRecordTxn(txn, testUserID, account); err != nil {
					return err
				}
				return write(t, s, account)
			})
			if !errors.Is(err, badger.ErrConflict) {
				t.Fatalf("delete = %v, want a conflict", err)
			}
		})
	}
}

func TestRestore_KeepsAnIncompleteImportIncomplete(t *testing.T) {
	setCommitChunk(t, 2)
	_, src := newTestHandler(t)
	addAccountWithIBAN(t, src, "Main", "DE12345678901234567890")
	svc := NewImportService(src.Store, testLogger())
	csv := dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00"), dkbRow("05.04.26", "C", "-3,00"))
	preview := previewCSV(t, svc, "dkb.csv", csv)
	interruptedImport(t, svc, CommitRequest{PreviewID: preview.PreviewID, UserID: testUserID})
	data, err := (&Module{store: src.Store}).ExportSection(t.Context(), testUserID)
	if err != nil {
		t.Fatal(err)
	}

	setCommitChunk(t, 1)
	_, dst := newTestHandler(t)
	if err := (&Module{store: dst.Store}).ImportSection(t.Context(), testUserID, data, module.NewImportResult()); err != nil {
		t.Fatal(err)
	}
	batches, _ := dst.ListLedgerImports(t.Context(), testUserID)
	if len(batches) != 1 || batches[0].Status != ImportStatusImporting || batches[0].ImportedRows != 2 {
		t.Fatalf("batches = %+v", batches)
	}
	if n := keysWith(t, dst, "/txn/"); n != 2 {
		t.Fatalf("%d transactions, want 2", n)
	}
	h := &Handler{store: dst.Store, logger: testLogger(), ledgerImport: NewImportService(dst.Store, testLogger())}
	if rec := postPreviewOf(t, newMux(h), "dkb.csv", csv); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"import_incomplete"`) {
		t.Fatalf("preview of the file = %d %s", rec.Code, rec.Body.String())
	}
}

func transactionNamed(t *testing.T, s *testStores, account uuid.UUID, name string) LedgerTransaction {
	t.Helper()
	txns, err := s.ListLedgerTransactions(t.Context(), testUserID, account)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(txns, func(x LedgerTransaction) bool { return x.CounterpartyName == name })
	if i < 0 {
		t.Fatalf("no transaction of %s", name)
	}
	return txns[i]
}

func TestRestore_BringsBackATransactionDeletedOnItsOwn(t *testing.T) {
	_, s := newTestHandler(t)
	account := addAccountWithIBAN(t, s, "Main", "DE12345678901234567890")
	svc := NewImportService(s.Store, testLogger())
	importCSV(t, svc, "dkb.csv", dkbCSVWithRows(dkbRow("03.04.26", "A", "-1,00"), dkbRow("04.04.26", "B", "-2,00")))
	m := &Module{store: s.Store}
	backup, err := m.ExportSection(t.Context(), testUserID)
	if err != nil {
		t.Fatal(err)
	}

	// the fingerprint of the deleted transaction outlives the account
	if err := s.DeleteLedgerTransaction(t.Context(), testUserID, transactionNamed(t, s, account, "A").ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLedgerAccount(t.Context(), testUserID, account); err != nil {
		t.Fatal(err)
	}
	res := module.NewImportResult()
	if err := m.ImportSection(t.Context(), testUserID, backup, res); err != nil {
		t.Fatal(err)
	}
	if txns, _ := s.ListLedgerTransactions(t.Context(), testUserID, account); len(txns) != 2 || len(res.Warnings) != 0 {
		t.Fatalf("restored %d transactions, warnings %v", len(txns), res.Warnings)
	}
}

// The rows of a file are matched with the categories before they are stored.
func TestCommitLedgerImport_CategoryDeletedSinceTheMatch(t *testing.T) {
	s := newTestStore(t)
	account := addAccount(t, s, "Main")
	batch, txns := newBatch(account, 2)
	kept := addCategoryWith(t, s, "Groceries", nil)
	gone := uuid.New()
	txns[0].CategoryID, txns[0].CategorizationSource = &kept, LedgerCategorizationKeyword
	txns[1].CategoryID, txns[1].CategorizationSource = &gone, LedgerCategorizationKeyword
	if _, err := s.CommitLedgerImportWithBalance(t.Context(), testUserID, batch, txns, nil); err != nil {
		t.Fatal(err)
	}
	for i, want := range []*uuid.UUID{&kept, nil} {
		got, err := s.GetLedgerTransaction(t.Context(), testUserID, txns[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		if (got.CategoryID == nil) != (want == nil) || want != nil && *got.CategoryID != *want {
			t.Errorf("category of row %d = %v, want %v", i, got.CategoryID, want)
		}
		if want == nil && (got.CategorizationSource != LedgerCategorizationNone || got.ReviewStatus != LedgerTransactionReviewNeedsReview) {
			t.Errorf("row %d = %s, %s", i, got.CategorizationSource, got.ReviewStatus)
		}
	}
}
