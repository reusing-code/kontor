package core_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/categories"
	"github.com/reusing-code/kontor/backend/internal/core"
	"github.com/reusing-code/kontor/backend/internal/modules/contracts"
	"github.com/reusing-code/kontor/backend/internal/modules/ledger"
	"github.com/reusing-code/kontor/backend/internal/modules/purchases"
	"github.com/reusing-code/kontor/backend/internal/paperless"
)

func (h *exportHarness) set(t *testing.T, key, value string) {
	t.Helper()
	if err := h.engine.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte("u/"+exportTestUser+"/"+key), []byte(value))
	}); err != nil {
		t.Fatal(err)
	}
}

// customise gives an account without entries what such an account can have:
// renamed categories, a connected bank, a pending consent, a rejected group
// of recurring payments, the fingerprint of a deleted transaction, settings.
func (h *exportHarness) customise(t *testing.T, tombstone string) {
	t.Helper()
	ctx := t.Context()
	for _, m := range h.modules() {
		if err := m.Seed(ctx, exportTestUser); err != nil {
			t.Fatal(err)
		}
	}
	own, err := h.catStore.List(ctx, exportTestUser, contracts.ModuleID)
	if err != nil || len(own) == 0 {
		t.Fatalf("contract categories = %v, %v", own, err)
	}
	own[0].Name, own[0].NameKey = "My insurances", ""
	if err := h.catStore.Update(ctx, exportTestUser, contracts.ModuleID, own[0]); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	parent := ledger.LedgerCategory{ID: uuid.New(), Name: "Dog", CreatedAt: now, UpdatedAt: now}
	child := ledger.LedgerCategory{ID: uuid.New(), Name: "Vet", ParentID: &parent.ID, MatchWords: []string{"vet"}, CreatedAt: now, UpdatedAt: now}
	for _, c := range []ledger.LedgerCategory{parent, child} {
		if err := h.ledger.Store().CreateLedgerCategory(ctx, exportTestUser, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.ledger.Store().PutLedgerBankConnection(ctx, exportTestUser, ledger.LedgerBankConnection{
		ID: uuid.New(), ASPSPName: "DKB", ASPSPCountry: "DE", EncryptedSessionID: "session", AuthorizedAt: now, ValidUntil: now.AddDate(0, 3, 0),
		Accounts: []ledger.LedgerBankAccount{{UID: "u1", IBAN: "DE111", Currency: "EUR"}}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	h.set(t, "mod/ledger/bstate/pending", `{"expiresAt":"2030-01-01T00:00:00Z"}`)
	h.set(t, "mod/ledger/recur/0123456789abcdef", `{"transactionIds":[],"status":"rejected","createdAt":"2026-01-01T00:00:00Z"}`)
	h.set(t, "mod/ledger/idx/txn_fp/"+tombstone, uuid.NewString())
	if err := h.coreStore.UpdateSettings(ctx, exportTestUser, core.UserSettings{RenewalDays: 77, ReminderFrequency: "monthly"}); err != nil {
		t.Fatal(err)
	}
}

// Every single write of a restore fails once. Each time the account must be
// what it was before, byte by byte, and the last attempt succeeds.
func TestImport_RollsBackWhereverItFails(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	if err := src.coreStore.UpdateSettings(t.Context(), exportTestUser, core.UserSettings{RenewalDays: 42, ReminderFrequency: "weekly"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []paperless.Link{
		{EntityType: paperless.EntityContract, EntityID: data.contract.ID.String(), DocumentID: 1},
		{EntityType: paperless.EntityTransaction, EntityID: data.transaction.ID.String(), DocumentID: 2},
	} {
		if err := src.paperless.PutLink(t.Context(), exportTestUser, l); err != nil {
			t.Fatal(err)
		}
	}
	raw := exportFull(t, src)

	dst := newExportHarness(t)
	dst.customise(t, data.transaction.Fingerprint)
	before := dst.dump(t)
	fault := errors.New("disk full")
	for failAt := 1; ; failAt++ {
		writes := 0
		dst.engine.SetWriteFault(func() error {
			if writes++; writes == failAt {
				return fault
			}
			return nil
		})
		rec := dst.do(t, "POST", "/api/v1/import", raw)
		dst.engine.SetWriteFault(nil)
		if rec.Code == http.StatusOK {
			if writes >= failAt {
				t.Fatalf("write %d failed and the import succeeded", failAt)
			}
			if failAt < 20 {
				t.Fatalf("the import has only %d writes, the test shows nothing", writes)
			}
			break
		}
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"import_failed"`) {
			t.Fatalf("write %d: import = %d %s", failAt, rec.Code, rec.Body)
		}
		if assertSameData(t, before, dst.dump(t)); t.Failed() {
			t.Fatalf("after a failure of write %d", failAt)
		}
	}

	if got := exportFull(t, dst); !sameModules(t, raw, got) {
		t.Errorf("the last import restored something else:\n%s\nwant\n%s", got, raw)
	}
}

func sameModules(t *testing.T, a, b []byte) bool {
	t.Helper()
	x, y := decodeExport(t, a), decodeExport(t, b)
	for _, f := range []exportFile{x, y} {
		delete(f, "exportedAt")
	}
	return string(x.encode(t)) == string(y.encode(t))
}

// A ledger import adds its transactions to entries of modules that are not in
// the file; a failure takes exactly those off again.
func TestImport_RollsBackLinksOnOtherModules(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	raw := exportFull(t, src)

	dst := newExportHarness(t)
	dst.customise(t, "deleted")
	ctx := t.Context()
	if err := dst.catStore.Create(ctx, exportTestUser, purchases.ModuleID, data.purchaseCategory); err != nil {
		t.Fatal(err)
	}
	if err := dst.purchases.Store().Create(ctx, exportTestUser, data.purchase); err != nil {
		t.Fatal(err)
	}
	before := dst.dump(t)

	purchaseKey := "u/" + exportTestUser + "/mod/purchases/pur/" + data.purchase.ID.String()
	linked := false
	dst.engine.SetWriteFault(func() error {
		// fail at the first write after the purchase got its link
		if !linked {
			linked = strings.Contains(dst.dump(t)[purchaseKey], data.transaction.ID.String())
			if linked {
				return errors.New("disk full")
			}
		}
		return nil
	})
	rec := dst.do(t, "POST", "/api/v1/modules/ledger/import", raw)
	dst.engine.SetWriteFault(nil)
	if rec.Code != http.StatusInternalServerError || !linked {
		t.Fatalf("import = %d %s, purchase linked: %v", rec.Code, rec.Body, linked)
	}
	assertSameData(t, before, dst.dump(t))

	if rec := dst.do(t, "POST", "/api/v1/modules/ledger/import", raw); rec.Code != http.StatusOK {
		t.Fatalf("second import = %d %s", rec.Code, rec.Body)
	}
	p, err := dst.purchases.Store().Get(ctx, exportTestUser, data.purchase.ID)
	if err != nil || !slices.Equal(p.LinkedTransactionIDs, []uuid.UUID{data.transaction.ID}) {
		t.Errorf("purchase links = %v, %v", p.LinkedTransactionIDs, err)
	}
}

// A bank sync can map a restored account and store transactions in it before
// the import fails. The connection stays, without the mapping.
func TestImport_RollbackUnmapsBankAccounts(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	raw := exportFull(t, src)
	dst := newExportHarness(t)
	dst.customise(t, "deleted")
	before := dst.dump(t)
	store := dst.ledger.Store()
	ctx := t.Context()

	synced := false
	dst.engine.SetWriteFault(func() error {
		if synced {
			return nil
		}
		if _, err := store.GetLedgerTransaction(ctx, exportTestUser, data.transaction.ID); err != nil {
			return nil
		}
		synced = true
		connections, err := store.ListLedgerBankConnections(ctx, exportTestUser)
		if err != nil || len(connections) != 1 {
			return fmt.Errorf("connections = %+v, %w", connections, err)
		}
		if _, err := store.ModifyLedgerBankConnection(ctx, exportTestUser, connections[0].ID, func(c *ledger.LedgerBankConnection) {
			c.Accounts[0].LedgerAccountID = &data.account.ID
		}); err != nil {
			return err
		}
		batch := ledger.LedgerImportBatch{ID: uuid.New(), AccountID: data.account.ID, SourceType: "enablebanking", Status: ledger.ImportStatusCommitted}
		row := ledger.LedgerTransaction{ID: uuid.New(), AccountID: data.account.ID, BookingDate: "2026-07-01", AmountMinor: -100, Currency: "EUR", Fingerprint: "eb1:x", ImportBatchID: batch.ID}
		if _, err := store.CommitLedgerSync(ctx, exportTestUser, batch, []ledger.LedgerTransaction{row}); err != nil {
			return err
		}
		return errors.New("disk full")
	})
	rec := dst.do(t, "POST", "/api/v1/import", raw)
	dst.engine.SetWriteFault(nil)
	if rec.Code != http.StatusInternalServerError || !synced {
		t.Fatalf("import = %d %s, synced: %v", rec.Code, rec.Body, synced)
	}
	after := dst.dump(t)
	connections, err := store.ListLedgerBankConnections(ctx, exportTestUser)
	if err != nil || len(connections) != 1 || connections[0].EncryptedSessionID != "session" || connections[0].Accounts[0].LedgerAccountID != nil {
		t.Errorf("connections = %+v, %v", connections, err)
	}
	isConnection := func(key, _ string) bool { return strings.Contains(key, "/bconn/") }
	maps.DeleteFunc(before, isConnection)
	maps.DeleteFunc(after, isConnection)
	assertSameData(t, before, after)
}

func TestImport_SaysWhenTheRollbackFails(t *testing.T) {
	src := newExportHarness(t)
	seedAllModules(t, src)
	raw := exportFull(t, src)
	dst := newExportHarness(t)
	writes := 0
	dst.engine.SetWriteFault(func() error {
		if writes++; writes > 5 {
			return errors.New("disk full")
		}
		return nil
	})
	rec := dst.do(t, "POST", "/api/v1/import", raw)
	dst.engine.SetWriteFault(nil)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"import_left_data"`) {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	// deleting the data of the modules is the way out
	for _, m := range dst.modules() {
		if err := m.DeleteData(t.Context(), exportTestUser); err != nil {
			t.Fatal(err)
		}
	}
	if rec := dst.do(t, "POST", "/api/v1/import", raw); rec.Code != http.StatusOK {
		t.Fatalf("import after deleting the data = %d %s", rec.Code, rec.Body)
	}
}

// A closed browser tab or a proxy timeout must not leave a part of the file.
func TestImport_GoesOnWithoutTheClient(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	raw := exportFull(t, src)
	dst := newExportHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	dst.engine.SetWriteFault(func() error {
		cancel()
		return nil
	})
	rec := dst.doContext(ctx, "POST", "/api/v1/import", raw)
	dst.engine.SetWriteFault(nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	if _, err := dst.ledger.Store().GetLedgerEmailOrder(t.Context(), exportTestUser, data.emailOrder.ID); err != nil {
		t.Errorf("the last record of the file: %v", err)
	}
}

func TestImport_OneAtATime(t *testing.T) {
	src := newExportHarness(t)
	seedAllModules(t, src)
	raw := exportFull(t, src)
	dst := newExportHarness(t)
	if err := dst.catStore.Create(t.Context(), exportTestUser, contracts.ModuleID, categories.Category{ID: uuid.New(), Name: "Misc"}); err != nil {
		t.Fatal(err)
	}
	var second []int
	asked := false
	dst.engine.SetWriteFault(func() error {
		if !asked {
			asked = true
			second = append(second, dst.do(t, "POST", "/api/v1/import", raw).Code, dst.do(t, "DELETE", "/api/v1/modules/contracts/data", nil).Code)
		}
		return nil
	})
	rec := dst.do(t, "POST", "/api/v1/import", raw)
	dst.engine.SetWriteFault(nil)
	if rec.Code != http.StatusOK || !slices.Equal(second, []int{http.StatusConflict, http.StatusConflict}) {
		t.Errorf("import = %d %s, the other requests = %v", rec.Code, rec.Body, second)
	}
}
