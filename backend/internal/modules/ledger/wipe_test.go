package ledger

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

func wipeModule(s *testStores) *Module {
	return &Module{store: s.Store, handler: &Handler{store: s.Store, logger: slog.New(slog.DiscardHandler)}}
}

func TestDeleteData_LargeAccount(t *testing.T) {
	s := newTestStore(t)
	account := addAccount(t, s, "Main")
	batch, txns := newBatch(account, 1500)
	if _, err := s.CommitLedgerImport(t.Context(), testUserID, batch, txns); err != nil {
		t.Fatal(err)
	}
	// transactions whose account is gone, and tombstones of deleted ones
	orphanBatch, orphans := newBatch(uuid.New(), 450)
	if _, err := s.CommitLedgerImport(t.Context(), testUserID, orphanBatch, orphans); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLedgerTransaction(t.Context(), testUserID, txns[0].ID); err != nil {
		t.Fatal(err)
	}
	contract := s.addContract(t, testUserID)
	for _, id := range []uuid.UUID{txns[1].ID, orphans[1].ID} {
		if _, _, err := s.LinkLedgerTransactionsToTarget(t.Context(), testUserID, []uuid.UUID{id}, LedgerTransactionReference{Type: LedgerReferenceContract, TargetID: contract}); err != nil {
			t.Fatal(err)
		}
	}

	if err := wipeModule(s).DeleteData(t.Context(), testUserID); err != nil {
		t.Fatal(err)
	}
	if n := keysWith(t, s, ""); n != 0 {
		t.Errorf("%d keys left", n)
	}
	if c, err := s.GetContract(t.Context(), testUserID, contract); err != nil || len(c.LinkedTransactionIDs) != 0 {
		t.Errorf("contract links = %v, %v", c.LinkedTransactionIDs, err)
	}
}

// A file commit, a sync and the work that follows them can run while the
// ledger is emptied; what they still write must not refer to anything deleted.
func TestDeleteData_DuringAFileCommit(t *testing.T) {
	setCommitChunk(t, 5)
	s := newTestStore(t)
	batch, txns := newBatch(addAccount(t, s, "Main"), 12)
	ctx := afterFirstChunk(t, func() error { return wipeModule(s).DeleteData(t.Context(), testUserID) })
	if _, err := s.CommitLedgerImportWithBalance(ctx, testUserID, batch, txns, nil); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("commit = %v, want ErrNotFound", err)
	}
	if n := keysWith(t, s, ""); n != 0 {
		t.Errorf("%d keys left", n)
	}

	if _, err := s.CommitLedgerSync(t.Context(), testUserID, batch, txns); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("sync = %v, want ErrNotFound", err)
	}
	record := recurringRecord{TransactionIDs: []uuid.UUID{txns[0].ID}, Status: recurringStatusPending}
	if err := s.putRecurringRecord(t.Context(), testUserID, strings.Repeat("a", recurringRefLength), record); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("recurring record = %v, want ErrNotFound", err)
	}
	if stored, err := s.PutLedgerCategorySuggestions(t.Context(), testUserID, []LedgerCategorySuggestion{{TransactionID: txns[0].ID}}); err != nil || len(stored) != 0 {
		t.Errorf("suggestions = %+v, %v", stored, err)
	}
	if n := keysWith(t, s, ""); n != 0 {
		t.Errorf("%d keys left", n)
	}
}
