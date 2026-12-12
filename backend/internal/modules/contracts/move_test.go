package contracts

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/categories"
)

func (env testEnv) move(t *testing.T, id uuid.UUID, body any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	env.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/contracts/"+id.String()+"/category", jsonBody(body)))
	return rec
}

func TestMoveContract(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	from, to := env.addCategory(t, "From"), env.addCategory(t, "To")
	con := makeTestContract(from.ID, "Phone")
	con.UpdatedAt = con.UpdatedAt.Add(-time.Hour)
	if err := env.store.Create(ctx, testUserID, con); err != nil {
		t.Fatal(err)
	}
	txnID := uuid.New()
	if err := env.store.e.Update(func(txn *badger.Txn) error { return env.store.AddLink(txn, testUserID, con.ID, txnID) }); err != nil {
		t.Fatal(err)
	}

	rec := env.move(t, con.ID, map[string]any{"categoryId": to.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("move = %d %s", rec.Code, rec.Body.String())
	}
	moved := decodeJSON[Contract](t, rec)
	if moved.ID != con.ID || moved.CategoryID != to.ID || moved.Name != "Phone" || !moved.UpdatedAt.After(con.UpdatedAt) {
		t.Errorf("moved = %+v, want a later updatedAt than %v", moved, con.UpdatedAt)
	}
	if l, _ := env.store.ListByCategory(ctx, testUserID, from.ID); len(l) != 0 {
		t.Errorf("old category lists %+v", l)
	}
	if l, _ := env.store.ListByCategory(ctx, testUserID, to.ID); len(l) != 1 || !slices.Equal(l[0].LinkedTransactionIDs, []uuid.UUID{txnID}) {
		t.Errorf("new category lists %+v", l)
	}

	rec = env.move(t, con.ID, map[string]any{"categoryId": to.ID})
	if same := decodeJSON[Contract](t, rec); rec.Code != http.StatusOK || same.CategoryID != to.ID || !same.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Errorf("same category = %d %+v, want updatedAt %v", rec.Code, same, moved.UpdatedAt)
	}
	if stored, _ := env.store.Get(ctx, testUserID, con.ID); !stored.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Errorf("no-op changed updatedAt to %v", stored.UpdatedAt)
	}
}

func TestMoveContract_Errors(t *testing.T) {
	env := newTestEnv(t)
	ctx := t.Context()
	cat := env.addCategory(t, "Cat")
	con := makeTestContract(cat.ID, "Phone")
	if err := env.store.Create(ctx, testUserID, con); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	purchaseCat := categories.New(uuid.New(), categories.CategoryInput{Name: "Hardware"}, now)
	if err := env.categories.Create(ctx, testUserID, "purchases", purchaseCat); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		id   uuid.UUID
		body any
		want int
	}{
		"unknown contract":   {uuid.New(), map[string]any{"categoryId": cat.ID}, http.StatusNotFound},
		"unknown category":   {con.ID, map[string]any{"categoryId": uuid.New()}, http.StatusBadRequest},
		"purchases category": {con.ID, map[string]any{"categoryId": purchaseCat.ID}, http.StatusBadRequest},
		"no category":        {con.ID, map[string]any{}, http.StatusBadRequest},
		"invalid category":   {con.ID, map[string]any{"categoryId": "nope"}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			if rec := env.move(t, tc.id, tc.body); rec.Code != tc.want {
				t.Errorf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if got, _ := env.store.Get(ctx, testUserID, con.ID); got.CategoryID != cat.ID {
		t.Errorf("category after failed moves = %s", got.CategoryID)
	}
}
