package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/modules/ledger"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

// linkedEntities creates one entity of every type, links the transaction to
// the others and gives each of them a document and a source email.
func (a *testApp) linkedEntities(t *testing.T, userID, jwt string) map[string]string {
	t.Helper()
	ids := a.entities(t, userID, jwt)
	for entityType, id := range ids {
		a.putLinks(t, userID, entityType, id)
		if entityType == "transaction" {
			continue
		}
		path := "/api/v1/ledger/transactions/" + ids["transaction"] + "/references"
		if status, body := a.request(t, "POST", path, jwt, `{"type":"`+entityType+`","targetId":"`+id+`"}`); status != http.StatusOK {
			t.Fatalf("linking %s = %d %s", entityType, status, body)
		}
	}
	return ids
}

func (a *testApp) userData(t *testing.T, userID string) map[string]string {
	t.Helper()
	data := map[string]string{}
	if err := a.engine.View(func(txn *badger.Txn) error {
		return storage.IteratePrefix(txn, []byte("u/"+userID+"/"), func(key, val []byte) error {
			data[string(key)] = string(val)
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDeleteModuleData(t *testing.T) {
	owns := map[string][]string{
		"contracts": {"contract"}, "purchases": {"purchase"}, "auto": {"vehicle", "cost"}, "ledger": {"transaction"},
	}
	for module, types := range owns {
		t.Run(module, func(t *testing.T) {
			a := newTestApp(t)
			userID, jwt := a.register(t, "wipe@example.com")
			neighbour, neighbourJWT := a.register(t, "neighbour@example.com")
			a.linkedEntities(t, neighbour, neighbourJWT)
			fresh := a.keysOf(t, userID, "/mod/"+module+"/")
			ids := a.linkedEntities(t, userID, jwt)
			othersBefore, neighbourBefore := a.keysOf(t, userID, "/mod/"), a.userData(t, neighbour)

			if status, body := a.request(t, "DELETE", "/api/v1/modules/"+module+"/data", jwt, ""); status != http.StatusNoContent {
				t.Fatalf("delete = %d %s", status, body)
			}

			// as after the registration: the same number of default categories
			left := a.keysOf(t, userID, "/mod/"+module+"/")
			if len(left) != len(fresh) || slices.ContainsFunc(left, func(key string) bool { return !strings.Contains(key, "/cat/") }) {
				t.Errorf("%d keys left, want %d default categories: %q", len(left), len(fresh), left)
			}
			// nothing anywhere names a deleted entity
			for key, value := range a.userData(t, userID) {
				for _, entityType := range types {
					if strings.Contains(key, ids[entityType]) || strings.Contains(value, ids[entityType]) {
						t.Errorf("%s still names the deleted %s: %s", key, entityType, value)
					}
				}
			}
			// the other modules keep their records
			for _, key := range othersBefore {
				if strings.Contains(key, "/mod/"+module+"/") || strings.Contains(key, "/elink") {
					continue
				}
				if len(a.keysOf(t, userID, key)) == 0 {
					t.Errorf("%s of another module is gone", key)
				}
			}
			if !maps.Equal(neighbourBefore, a.userData(t, neighbour)) {
				t.Error("the data of another user changed")
			}
			// and the module can be filled again
			a.entities(t, userID, jwt)
		})
	}
}

func TestDeleteModuleData_DisabledAndUnknownModule(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "wipe@example.com")
	ids := a.entities(t, userID, jwt)
	if status, body := a.request(t, "PUT", "/api/v1/settings", jwt, `{"renewalDays":90,"reminderFrequency":"disabled","enabledModules":["purchases"]}`); status != 200 {
		t.Fatalf("settings = %d %s", status, body)
	}
	if status, body := a.request(t, "DELETE", "/api/v1/modules/contracts/data", jwt, ""); status != http.StatusNoContent {
		t.Fatalf("delete of a disabled module = %d %s", status, body)
	}
	if left := a.keysOf(t, userID, ids["contract"]); len(left) != 0 {
		t.Errorf("left = %q", left)
	}
	if status, _ := a.request(t, "DELETE", "/api/v1/modules/recipes/data", jwt, ""); status != http.StatusNotFound {
		t.Errorf("unknown module = %d", status)
	}
}

func TestDeleteModuleData_BankConnection(t *testing.T) {
	connection := func(t *testing.T, a *testApp, userID string) ledger.LedgerBankConnection {
		t.Helper()
		store := ledger.NewStore(a.engine, link.NewRegistry())
		accounts, err := store.ListLedgerAccounts(t.Context(), userID)
		if err != nil || len(accounts) != 1 {
			t.Fatalf("accounts = %+v, %v", accounts, err)
		}
		c := ledger.LedgerBankConnection{ID: uuid.New(), ASPSPName: "DKB", ASPSPCountry: "DE", CreatedAt: time.Now().UTC(),
			Accounts: []ledger.LedgerBankAccount{{UID: "u1", Currency: "EUR", LedgerAccountID: &accounts[0].ID}}}
		if err := store.PutLedgerBankConnection(t.Context(), userID, c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	t.Run("must be disconnected first", func(t *testing.T) {
		a, _ := newBankTestApp(t)
		userID, jwt := a.register(t, "bank@example.com")
		a.linkedEntities(t, userID, jwt)
		c := connection(t, a, userID)
		before := a.userData(t, userID)
		status, body := a.request(t, "DELETE", "/api/v1/modules/ledger/data", jwt, "")
		if status != http.StatusConflict || !strings.Contains(body, `"bank_connected"`) {
			t.Fatalf("delete = %d %s", status, body)
		}
		if !maps.Equal(before, a.userData(t, userID)) {
			t.Error("the refused delete changed data")
		}
		if status, body := a.request(t, "DELETE", "/api/v1/ledger/bank/connections/"+c.ID.String(), jwt, ""); status != 200 {
			t.Fatalf("disconnect = %d %s", status, body)
		}
		if status, body := a.request(t, "DELETE", "/api/v1/modules/ledger/data", jwt, ""); status != http.StatusNoContent {
			t.Fatalf("delete after disconnecting = %d %s", status, body)
		}
	})

	t.Run("stays when the bank import is off", func(t *testing.T) {
		a := newTestApp(t)
		userID, jwt := a.register(t, "bank@example.com")
		a.linkedEntities(t, userID, jwt)
		c := connection(t, a, userID)
		if status, body := a.request(t, "DELETE", "/api/v1/modules/ledger/data", jwt, ""); status != http.StatusNoContent {
			t.Fatalf("delete = %d %s", status, body)
		}
		var stored ledger.LedgerBankConnection
		raw := a.userData(t, userID)["u/"+userID+"/mod/ledger/bconn/"+c.ID.String()]
		if err := json.Unmarshal([]byte(raw), &stored); err != nil || len(stored.Accounts) != 1 || stored.Accounts[0].LedgerAccountID != nil {
			t.Errorf("connection = %s, want it kept without the mapping", raw)
		}
	})
}

// postRows uploads a JSON item import and returns the response, or the error.
func (a *testApp) postRows(path, jwt, rows string) string {
	body := &bytes.Buffer{}
	form := multipart.NewWriter(body)
	file, err := form.CreateFormFile("file", "rows.json")
	if err != nil {
		return err.Error()
	}
	if _, err := io.WriteString(file, rows); err != nil {
		return err.Error()
	}
	if err := form.Close(); err != nil {
		return err.Error()
	}
	req, err := http.NewRequest("POST", a.srv.URL+path, body)
	if err != nil {
		return err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// Items created while their module is emptied either go too or are refused:
// none may be left in a category or on a vehicle that no longer exists.
func TestDeleteModuleData_WhileItemsAreImported(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "busy@example.com")
	ids := a.entities(t, userID, jwt)
	var contractRows, costRows []string
	for i := range 5000 {
		contractRows = append(contractRows, fmt.Sprintf(`{"category":"Insurance","name":"Contract %d","billingInterval":"monthly","startDate":"2026-01-01"}`, i))
		costRows = append(costRows, `{"type":"service","date":"2026-09-15"}`)
	}
	for _, tt := range []struct{ module, path, rows, record, parent string }{
		{"contracts", "/api/v1/contracts/import", strings.Join(contractRows, ","), "/con/", "categoryId"},
		{"auto", "/api/v1/vehicles/" + ids["vehicle"] + "/costs/import", strings.Join(costRows, ","), "/cost/", "vehicleId"},
	} {
		t.Run(tt.module, func(t *testing.T) {
			imported := make(chan string)
			go func() {
				imported <- a.postRows(tt.path, jwt, "["+tt.rows+"]")
			}()
			deadline := time.Now().Add(10 * time.Second)
			for len(a.keysOf(t, userID, tt.record)) < 20 {
				if time.Now().After(deadline) {
					t.Fatalf("the import stores nothing: %.200s", <-imported)
				}
			}
			if status, body := a.request(t, "DELETE", "/api/v1/modules/"+tt.module+"/data", jwt, ""); status != http.StatusNoContent {
				t.Fatalf("delete = %d %s", status, body)
			}
			result := <-imported
			for key, value := range a.userData(t, userID) {
				if !strings.Contains(key, "/mod/"+tt.module+"/") || strings.Contains(key, "/cat/") {
					continue
				}
				t.Errorf("left %s: %s", key, value)
			}
			if !strings.Contains(result, "not found") {
				t.Errorf("the import finished before the delete, the test shows nothing: %.200s", result)
			}
		})
	}
}
