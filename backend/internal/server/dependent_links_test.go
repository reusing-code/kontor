package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/config"
	"github.com/reusing-code/kontor/backend/internal/paperless/paperlesstest"
)

const elinkTestAccount = "6f1c2a55-0b2c-4f6e-9a55-6f8a4b1f2c3d"

// linkKeysOf are the keys other stores keep about one entity: a paperless
// document link and a source email with its reverse index.
func linkKeysOf(userID, entityType, id string) []string {
	const message = "<a/b@example.org>"
	return []string{
		"u/" + userID + "/paperless/link/" + entityType + "/" + id + "/7",
		"u/" + userID + "/mod/ledger/elink/" + entityType + "/" + id + "/" + elinkTestAccount + "/" + message,
		"u/" + userID + "/mod/ledger/idx/elink_msg/" + elinkTestAccount + "/" + message + "/" + entityType + "/" + id,
	}
}

func (a *testApp) putLinks(t *testing.T, userID, entityType, id string) {
	t.Helper()
	keys := linkKeysOf(userID, entityType, id)
	values := []map[string]any{
		{"entityType": entityType, "entityId": id, "documentId": 7, "title": "Invoice"},
		{"entityType": entityType, "entityId": id, "emailAccountId": elinkTestAccount, "accountName": "Mail"},
		{"entityType": entityType, "entityId": id},
	}
	if err := a.engine.Update(func(txn *badger.Txn) error {
		for i, key := range keys {
			val, err := json.Marshal(values[i])
			if err != nil {
				return err
			}
			if err := txn.Set([]byte(key), val); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// keysOf lists the keys below u/{userId}/ that contain one of the parts.
func (a *testApp) keysOf(t *testing.T, userID string, parts ...string) []string {
	t.Helper()
	keys := []string{}
	if err := a.engine.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{Prefix: []byte("u/" + userID + "/")})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			key := string(it.Item().Key())
			if slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(key, p) }) {
				keys = append(keys, key)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return keys
}

func (a *testApp) linkKeys(t *testing.T, userID string) []string {
	t.Helper()
	return a.keysOf(t, userID, "/paperless/link/", "/elink/", "/elink_msg/")
}

func (a *testApp) get(t *testing.T, path, token string, out any) {
	t.Helper()
	status, body := a.request(t, "GET", path, token, "")
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, status, body)
	}
	if err := json.Unmarshal([]byte(body), out); err != nil {
		t.Fatal(err)
	}
}

func TestDeletingAnEntityDeletesItsLinks(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "links@example.com")
	ids := a.entities(t, userID, jwt)
	other := a.entities(t, userID, jwt)
	for entityType, id := range ids {
		a.putLinks(t, userID, entityType, id)
		a.putLinks(t, userID, entityType, other[entityType])
	}

	var purchase struct {
		CategoryID string `json:"categoryId"`
	}
	a.get(t, "/api/v1/purchases/"+other["purchase"], jwt, &purchase)
	var transaction struct {
		AccountID string `json:"accountId"`
	}
	a.get(t, "/api/v1/ledger/transactions/"+other["transaction"], jwt, &transaction)

	remove := func(path string, gone ...string) {
		t.Helper()
		if status, body := a.request(t, "DELETE", path, jwt, ""); status != http.StatusNoContent {
			t.Fatalf("DELETE %s = %d %s", path, status, body)
		}
		left := a.linkKeys(t, userID)
		for _, id := range gone {
			for _, key := range left {
				if strings.Contains(key, id) {
					t.Errorf("DELETE %s left %s", path, key)
				}
			}
		}
	}
	remove("/api/v1/contracts/"+ids["contract"], ids["contract"])
	remove("/api/v1/purchases/"+ids["purchase"], ids["purchase"])
	remove("/api/v1/costs/"+ids["cost"], ids["cost"])
	remove("/api/v1/ledger/transactions/"+ids["transaction"], ids["transaction"])
	if left := a.linkKeys(t, userID); len(left) != 3*6 {
		t.Fatalf("%d link keys left, want those of the vehicle and the five other entities: %q", len(left), left)
	}
	var links []struct {
		EntityID string `json:"entityId"`
	}
	a.get(t, "/api/v1/paperless/links/contract", jwt, &links)
	if len(links) != 1 || links[0].EntityID != other["contract"] {
		t.Errorf("contract links = %+v", links)
	}

	// the cascades
	remove("/api/v1/vehicles/"+other["vehicle"], other["vehicle"], other["cost"])
	remove("/api/v1/modules/purchases/categories/"+purchase.CategoryID, other["purchase"])
	remove("/api/v1/ledger/accounts/"+transaction.AccountID, other["transaction"])
	remove("/api/v1/vehicles/"+ids["vehicle"], ids["vehicle"])
	if left := a.linkKeys(t, userID); len(left) != 3 {
		t.Errorf("left = %q, want only the links of the other contract", left)
	}
}

// Deletes of earlier versions left links behind; the core migration removes
// them once.
func TestStartupSweepsLinksOfDeletedEntities(t *testing.T) {
	a := newTestApp(t)
	userID, jwt := a.register(t, "sweep@example.com")
	ids := a.entities(t, userID, jwt)
	var want []string
	keep := func(entityType, id string) {
		a.putLinks(t, userID, entityType, id)
		want = append(want, linkKeysOf(userID, entityType, id)...)
	}
	for entityType, id := range ids {
		keep(entityType, id)
		a.putLinks(t, userID, entityType, uuid.NewString())
	}
	// a type this version does not know may belong to a newer one
	keep("recipe", uuid.NewString())
	// more than one chunk
	for range 250 {
		a.putLinks(t, userID, "contract", uuid.NewString())
	}
	slices.Sort(want)

	setCoreVersion := func(v byte) {
		t.Helper()
		if err := a.engine.Update(func(txn *badger.Txn) error {
			return txn.Set([]byte("_meta/schema/core"), []byte{0, 0, 0, 0, 0, 0, 0, v})
		}); err != nil {
			t.Fatal(err)
		}
	}
	restart := func() {
		t.Helper()
		var logs strings.Builder
		cfg := config.Config{JWTSecret: string(appJWTSecret), FXRatesURL: "off", Registration: config.RegistrationOpen}
		if _, err := New(cfg, slog.New(slog.NewTextHandler(&logs, nil)), a.engine).buildApp(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logs.String(), userID) || strings.Contains(logs.String(), ids["contract"]) {
			t.Errorf("the log names data: %s", logs.String())
		}
	}

	restart()
	if left := a.linkKeys(t, userID); len(left) == len(want) {
		t.Fatal("swept without a pending migration")
	}
	for range 2 {
		setCoreVersion(1)
		restart()
		if left := a.linkKeys(t, userID); !slices.Equal(left, want) {
			t.Fatalf("%d keys left, want %d", len(left), len(want))
		}
	}
}

func TestAttachingToAMissingEntityIsRefused(t *testing.T) {
	fake := paperlesstest.New(t)
	fake.AddDocument(paperlesstest.Document{ID: 7, Title: "Invoice"})
	a := newTestApp(t)
	userID, jwt := a.register(t, "missing@example.com")
	a.configurePaperless(t, jwt, fake.URL)
	payload := `{"entityUrl":"https://kontor.example.com/x","documents":[{"id":7,"title":"Invoice"}]}`
	for entityType := range a.entities(t, userID, jwt) {
		path := "/api/v1/paperless/links/" + entityType + "/" + uuid.NewString()
		if status, body := a.request(t, "POST", path, jwt, payload); status != http.StatusNotFound {
			t.Errorf("attach to an unknown %s = %d %s, want 404", entityType, status, body)
		}
	}
	if left := a.linkKeys(t, userID); len(left) != 0 {
		t.Errorf("stored %q", left)
	}
}
