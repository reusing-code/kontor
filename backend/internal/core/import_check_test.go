package core_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/core"
	"github.com/reusing-code/kontor/backend/internal/modules/contracts"
	"github.com/reusing-code/kontor/backend/internal/modules/ledger"
	"github.com/reusing-code/kontor/backend/internal/paperless"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// dump returns every key of the test user with its value.
func (h *exportHarness) dump(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := h.engine.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, []byte("u/"+exportTestUser+"/"), func(key, val []byte) error {
			out[string(key)] = string(val)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSameData(t *testing.T, before, after map[string]string) {
	t.Helper()
	for _, key := range slices.Sorted(maps.Keys(after)) {
		if old, ok := before[key]; !ok {
			t.Errorf("new key %s", key)
		} else if old != after[key] {
			t.Errorf("changed %s: %s -> %s", key, old, after[key])
		}
	}
	for _, key := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[key]; !ok {
			t.Errorf("lost key %s", key)
		}
	}
}

type jsonObject = map[string]any

// exportFile is a decoded export, to be changed and imported again.
type exportFile jsonObject

func decodeExport(t *testing.T, raw []byte) exportFile {
	t.Helper()
	var f exportFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f exportFile) module(id string) jsonObject {
	return f["modules"].(jsonObject)[id].(jsonObject)
}

func (f exportFile) records(module, key string) []any {
	return f.module(module)[key].([]any)
}

func (f exportFile) first(module, key string) jsonObject {
	return f.records(module, key)[0].(jsonObject)
}

// repeat appends a copy of the first record with the changes.
func (f exportFile) repeat(module, key string, changes jsonObject) {
	record := maps.Clone(f.first(module, key))
	maps.Copy(record, changes)
	f.module(module)[key] = append(f.records(module, key), record)
}

func (f exportFile) encode(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (h *exportHarness) importFile(t *testing.T, f exportFile) importResultBody {
	t.Helper()
	rec := h.do(t, "POST", "/api/v1/import", f.encode(t))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body)
	}
	return decodeBody[importResultBody](t, rec)
}

// A file with a record the app cannot have exported is refused before the
// first write, naming the record; the same file without it imports.
func TestImport_RefusesABrokenFileBeforeWriting(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	raw := exportFull(t, src)
	unknown := uuid.NewString()

	for name, tt := range map[string]struct {
		change func(f exportFile)
		want   string
	}{
		"duplicate contract":          {func(f exportFile) { f.repeat("contracts", "contracts", nil) }, "contract " + data.contract.ID.String() + " occurs more than once"},
		"duplicate contract category": {func(f exportFile) { f.repeat("contracts", "categories", nil) }, "contract category " + data.contractCategory.ID.String()},
		"duplicate purchase":          {func(f exportFile) { f.repeat("purchases", "purchases", nil) }, "purchase " + data.purchase.ID.String()},
		"duplicate vehicle":           {func(f exportFile) { f.repeat("auto", "vehicles", nil) }, "vehicle " + data.vehicle.ID.String()},
		"duplicate cost":              {func(f exportFile) { f.repeat("auto", "costEntries", nil) }, "cost entry " + data.costEntry.ID.String()},
		"cost of unknown vehicle": {func(f exportFile) { f.first("auto", "costEntries")["vehicleId"] = unknown },
			"cost entry " + data.costEntry.ID.String() + " belongs to vehicle " + unknown},
		"duplicate ledger account":  {func(f exportFile) { f.repeat("ledger", "accounts", nil) }, "ledger account " + data.account.ID.String()},
		"second account with IBAN":  {func(f exportFile) { f.repeat("ledger", "accounts", jsonObject{"id": unknown}) }, "ledger account " + unknown + " has the IBAN of account " + data.account.ID.String()},
		"duplicate ledger category": {func(f exportFile) { f.repeat("ledger", "categories", nil) }, "ledger category "},
		"cycle of categories": {func(f exportFile) {
			for _, c := range f.records("ledger", "categories") {
				if c := c.(jsonObject); c["id"] == data.ledgerParentCat.ID.String() {
					c["parentId"] = data.ledgerChildCat.ID.String()
				}
			}
		}, "is in a cycle of parents"},
		"duplicate import":        {func(f exportFile) { f.repeat("ledger", "imports", nil) }, "ledger import " + data.batch.ID.String()},
		"file imported twice":     {func(f exportFile) { f.repeat("ledger", "imports", jsonObject{"id": unknown}) }, "ledger import " + unknown + " is of the same file"},
		"duplicate transaction":   {func(f exportFile) { f.repeat("ledger", "transactions", nil) }, "ledger transaction " + data.transaction.ID.String()},
		"duplicate email account": {func(f exportFile) { f.repeat("ledger", "emailAccounts", nil) }, "email account " + data.emailAccount.ID.String()},
		"broken email account": {func(f exportFile) { f.first("ledger", "emailAccounts")["security"] = "ssl" },
			"email account " + data.emailAccount.ID.String() + " has invalid connection settings"},
		"duplicate email order": {func(f exportFile) { f.repeat("ledger", "emailOrders", nil) }, "email order " + data.emailOrder.ID.String()},
		"renewal days":          {func(f exportFile) { f["settings"].(jsonObject)["renewalDays"] = 0 }, "settings: renewalDays must be"},
		"reminder frequency":    {func(f exportFile) { f["settings"].(jsonObject)["reminderFrequency"] = "daily" }, "settings: reminderFrequency must be"},
	} {
		t.Run(name, func(t *testing.T) {
			dst := newExportHarness(t)
			for _, m := range dst.modules() {
				if err := m.Seed(t.Context(), exportTestUser); err != nil {
					t.Fatal(err)
				}
			}
			before := dst.dump(t)
			f := decodeExport(t, raw)
			tt.change(f)
			rec := dst.do(t, "POST", "/api/v1/import", f.encode(t))
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tt.want) {
				t.Fatalf("import = %d %s, want 400 with %q", rec.Code, rec.Body, tt.want)
			}
			assertSameData(t, before, dst.dump(t))

			dst.importFile(t, decodeExport(t, raw))
		})
	}
}

// What Kontor itself can have exported is repaired.
func TestImport_RepairsWhatAnExportCanContain(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	raw := exportFull(t, src)
	unknown := uuid.New()
	ctx := t.Context()
	transaction := func(t *testing.T, h *exportHarness) ledger.LedgerTransaction {
		t.Helper()
		txn, err := h.ledger.Store().GetLedgerTransaction(ctx, exportTestUser, data.transaction.ID)
		if err != nil {
			t.Fatal(err)
		}
		return txn
	}

	for name, tt := range map[string]struct {
		change  func(f exportFile)
		warning string
		check   func(t *testing.T, h *exportHarness)
	}{
		"contract in an unknown category": {
			func(f exportFile) { f.first("contracts", "contracts")["categoryId"] = unknown },
			"contracts: category " + unknown.String() + " is not in the file",
			func(t *testing.T, h *exportHarness) {
				category, err := h.catStore.Get(ctx, exportTestUser, contracts.ModuleID, unknown)
				if err != nil || category.Name != "Restored category "+unknown.String()[:8] {
					t.Errorf("new category = %+v, %v", category, err)
				}
				if c, err := h.contracts.Store().ListByCategory(ctx, exportTestUser, unknown); err != nil || len(c) != 1 {
					t.Errorf("contracts of the new category = %+v, %v", c, err)
				}
			},
		},
		"purchase in an unknown category": {
			func(f exportFile) { f.first("purchases", "purchases")["categoryId"] = unknown },
			"purchases: category " + unknown.String() + " is not in the file",
			func(t *testing.T, h *exportHarness) {
				if p, err := h.purchases.Store().ListByCategory(ctx, exportTestUser, unknown); err != nil || len(p) != 1 {
					t.Errorf("purchases of the new category = %+v, %v", p, err)
				}
			},
		},
		"ledger category with an unknown parent": {
			func(f exportFile) {
				for _, c := range f.records("ledger", "categories") {
					if c := c.(jsonObject); c["id"] == data.ledgerChildCat.ID.String() {
						c["parentId"] = unknown
					}
				}
			},
			"ledger: the parent " + unknown.String() + ` of category "Rent" is not in the file`,
			func(t *testing.T, h *exportHarness) {
				if c, err := h.ledger.Store().GetLedgerCategory(ctx, exportTestUser, data.ledgerChildCat.ID); err != nil || c.ParentID != nil {
					t.Errorf("category = %+v, %v", c, err)
				}
			},
		},
		"unknown category of a transaction": {
			func(f exportFile) {
				txn := f.first("ledger", "transactions")
				txn["categoryId"], txn["reviewStatus"], txn["categorizationSource"] = unknown, "reviewed", "manual"
			},
			"ledger: removed the unknown category of 1 transaction(s)",
			func(t *testing.T, h *exportHarness) {
				if txn := transaction(t, h); txn.CategoryID != nil || txn.ReviewStatus != ledger.LedgerTransactionReviewNeedsReview || txn.CategorizationSource != ledger.LedgerCategorizationNone {
					t.Errorf("transaction = %+v", txn)
				}
			},
		},
		"transfer without its other side": {
			func(f exportFile) {
				txn := f.first("ledger", "transactions")
				txn["transferPairTransactionId"], txn["specialCategory"] = unknown, ledger.LedgerSpecialCategoryInternalTransfer
			},
			"ledger: unlinked 1 internal transfer(s)",
			func(t *testing.T, h *exportHarness) {
				if txn := transaction(t, h); txn.TransferPairTransactionID != nil || txn.SpecialCategory != "" || txn.ReviewStatus != ledger.LedgerTransactionReviewNeedsReview {
					t.Errorf("transaction = %+v", txn)
				}
			},
		},
		"transaction of an unknown account": {
			func(f exportFile) {
				f.first("ledger", "transactions")["accountId"] = unknown
			},
			"ledger: account " + unknown.String() + " is not in the file",
			func(t *testing.T, h *exportHarness) {
				if _, err := h.ledger.Store().GetLedgerAccount(ctx, exportTestUser, unknown); err != nil {
					t.Errorf("new account: %v", err)
				}
				if txn := transaction(t, h); txn.AccountID != unknown || len(txn.References) != 2 {
					t.Errorf("transaction = %+v", txn)
				}
				if err := h.ledger.Store().DeleteLedgerAccount(ctx, exportTestUser, unknown); err != nil {
					t.Errorf("the new account cannot be deleted: %v", err)
				}
			},
		},
		"two transactions with one fingerprint": {
			func(f exportFile) { f.repeat("ledger", "transactions", jsonObject{"id": unknown}) },
			"ledger: skipped 1 transaction(s) with the fingerprint of another one",
			func(t *testing.T, h *exportHarness) {
				p, err := h.purchases.Store().Get(ctx, exportTestUser, data.purchase.ID)
				if err != nil || !slices.Equal(p.LinkedTransactionIDs, []uuid.UUID{data.transaction.ID}) {
					t.Errorf("purchase links = %v, %v", p.LinkedTransactionIDs, err)
				}
			},
		},
		"order of an unknown email account": {
			func(f exportFile) { f.first("ledger", "emailOrders")["emailAccountId"] = unknown },
			"ledger: 1 email order(s) belong to an email account that is not in the file",
			func(t *testing.T, h *exportHarness) {
				order, err := h.ledger.Store().GetLedgerEmailOrder(ctx, exportTestUser, data.emailOrder.ID)
				if err != nil || !slices.Equal(order.LinkedTransactionIDs, []uuid.UUID{data.transaction.ID}) {
					t.Errorf("order = %+v, %v", order, err)
				}
			},
		},
		"module of another version in the settings": {
			func(f exportFile) {
				f["settings"].(jsonObject)["disabledModules"] = []string{"recipes", contracts.ModuleID}
				f["settings"].(jsonObject)["reminderFrequency"] = ""
			},
			`settings: ignored the unknown module "recipes"`,
			func(t *testing.T, h *exportHarness) {
				settings, err := h.coreStore.GetSettings(ctx, exportTestUser)
				if err != nil || !slices.Equal(settings.DisabledModules, []string{contracts.ModuleID}) || settings.ReminderFrequency != core.DefaultUserSettings().ReminderFrequency {
					t.Errorf("settings = %+v, %v", settings, err)
				}
			},
		},
		"field an input would refuse": {
			func(f exportFile) {
				f.first("contracts", "contracts")["name"] = strings.Repeat("x", 5000)
			},
			"",
			func(t *testing.T, h *exportHarness) {
				if c, err := h.contracts.Store().Get(ctx, exportTestUser, data.contract.ID); err != nil || len(c.Name) != 5000 {
					t.Errorf("contract = %d characters, %v", len(c.Name), err)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newExportHarness(t)
			f := decodeExport(t, raw)
			tt.change(f)
			result := h.importFile(t, f)
			// the password warning always comes with an email account
			warnings := slices.DeleteFunc(result.Warnings, func(w string) bool { return strings.Contains(w, "password") })
			want := 1
			if tt.warning == "" {
				want = 0
			}
			if len(warnings) != want || want == 1 && !strings.Contains(warnings[0], tt.warning) {
				t.Errorf("warnings = %q, want %q", warnings, tt.warning)
			}
			tt.check(t, h)

			// and the result exports a file that imports again
			newExportHarness(t).importFile(t, decodeExport(t, exportFull(t, h)))
		})
	}
}

func TestImport_SkipsPaperlessLinksWithoutEntity(t *testing.T) {
	src := newExportHarness(t)
	data := seedAllModules(t, src)
	f := decodeExport(t, exportFull(t, src))
	link := func(entityType, entityID string, documentID int) jsonObject {
		return jsonObject{"entityType": entityType, "entityId": entityID, "documentId": documentID, "title": "Doc"}
	}
	f["paperless"] = jsonObject{"links": []jsonObject{
		link(paperless.EntityContract, strings.ToUpper(data.contract.ID.String()), 1),
		link(paperless.EntityTransaction, data.transaction.ID.String(), 2),
		link("../../usr", data.contract.ID.String(), 3),
		link(paperless.EntityContract, "../../usr", 4),
		link(paperless.EntityContract, data.contract.ID.String(), 0),
		link(paperless.EntityContract, data.purchase.ID.String(), 5),
		link(paperless.EntityCost, uuid.NewString(), 6),
	}}

	dst := newExportHarness(t)
	result := dst.importFile(t, f)
	for _, want := range []string{
		"paperless: skipped 1 link(s) with an unknown entity type",
		"paperless: skipped 2 link(s) with an invalid entity or document ID",
		"paperless: skipped 2 link(s) of entities that are not in the file",
	} {
		if !slices.Contains(result.Warnings, want) {
			t.Errorf("warnings = %q, want %q", result.Warnings, want)
		}
	}
	links, err := dst.paperless.ListAllLinks(t.Context(), exportTestUser)
	if err != nil || len(links) != 2 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	// stored under the key the contract's page reads
	if of, err := dst.paperless.ListLinks(t.Context(), exportTestUser, paperless.EntityContract, data.contract.ID.String()); err != nil || len(of) != 1 {
		t.Errorf("links of the contract = %+v, %v", of, err)
	}
}
