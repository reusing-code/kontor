package purchases

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/categories"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

type handlerEnv struct {
	mod    *Module
	engine *storage.Engine
	mux    http.Handler
}

func newHandlerEnv(t *testing.T) handlerEnv {
	t.Helper()
	engine, err := storage.Open(t.TempDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close() })
	mod := New(engine, link.NewRegistry(), categories.NewStore(engine), slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	mod.RegisterRoutes(module.NewRouter(mux, nil))
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(middleware.SetUserID(r.Context(), testUserID)))
	})
	return handlerEnv{mod: mod, engine: engine, mux: wrapped}
}

func (e handlerEnv) serve(t *testing.T, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func importRequest(t *testing.T, field string, content []byte) *http.Request {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile(field, "purchases.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(content)
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/purchases/import", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func decode[T any](t *testing.T, r io.Reader) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(r).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (e handlerEnv) categoryNamed(t *testing.T, name string) (categories.Category, bool) {
	t.Helper()
	cats, err := e.mod.categories.List(t.Context(), testUserID, ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cats, func(c categories.Category) bool { return c.Name == name })
	if i < 0 {
		return categories.Category{}, false
	}
	return cats[i], true
}

func TestImportPurchases(t *testing.T) {
	env := newHandlerEnv(t)
	ctx := t.Context()
	if err := env.mod.Seed(ctx, testUserID); err != nil {
		t.Fatal(err)
	}
	hardware, _ := env.categoryNamed(t, "PC Hardware")
	kitchen, _ := env.categoryNamed(t, "Kitchen")

	rec := env.serve(t, importRequest(t, "file", []byte(`[
		{"category": "Garden", "itemName": " Mower ", "price": 299.5, "purchaseDate": "2026-04-01"},
		{"category": "garden", "itemName": "Hose"},
		{"category": "pcHardware", "itemName": "GPU"},
		{"category": "kitchen", "itemName": "Kettle"},
		{"category": "PC Hardware", "itemName": "Bad", "price": -1},
		{"category": "", "itemName": "No category"},
		{"category": "Kitchen", "itemName": "Bad date", "purchaseDate": "01.04.2026"}
	]`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", rec.Code, rec.Body.String())
	}
	res := decode[httputil.ImportResult](t, rec.Body)
	want := []httputil.ImportRowError{
		{Row: 5, Error: "price must not be negative"},
		{Row: 6, Error: "category is required"},
		{Row: 7, Error: "purchaseDate must be a date in YYYY-MM-DD format"},
	}
	if res.Created != 4 || !slices.Equal(res.Errors, want) {
		t.Errorf("result = %+v", res)
	}

	cats, _ := env.mod.categories.List(ctx, testUserID, ModuleID)
	if len(cats) != 6 {
		t.Errorf("categories = %+v, want the 5 seeded and Garden", cats)
	}
	garden, ok := env.categoryNamed(t, "Garden")
	if !ok {
		t.Fatal("Garden not created")
	}
	names := func(catID uuid.UUID) []string {
		list, err := env.mod.store.ListByCategory(ctx, testUserID, catID)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(list))
		for _, p := range list {
			out = append(out, p.ItemName)
		}
		slices.Sort(out)
		return out
	}
	if got := names(garden.ID); !slices.Equal(got, []string{"Hose", "Mower"}) {
		t.Errorf("Garden = %v", got)
	}
	if got := names(hardware.ID); !slices.Equal(got, []string{"GPU"}) {
		t.Errorf("PC Hardware = %v", got)
	}
	if got := names(kitchen.ID); !slices.Equal(got, []string{"Kettle"}) {
		t.Errorf("Kitchen = %v", got)
	}
}

func TestImportPurchases_RequestErrors(t *testing.T) {
	env := newHandlerEnv(t)
	for name, tc := range map[string]struct {
		req  *http.Request
		want int
		text string
	}{
		"invalid JSON":   {importRequest(t, "file", []byte(`{"itemName": "x"}`)), http.StatusBadRequest, "invalid JSON"},
		"missing file":   {importRequest(t, "other", []byte(`[]`)), http.StatusBadRequest, "missing file field"},
		"not multipart":  {httptest.NewRequest(http.MethodPost, "/api/v1/purchases/import", strings.NewReader("[]")), http.StatusBadRequest, "invalid multipart form"},
		"over the limit": {importRequest(t, "file", bytes.Repeat([]byte(" "), httputil.MaxItemImportBytes+1)), http.StatusRequestEntityTooLarge, "body_too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := env.serve(t, tc.req)
			if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.text) {
				t.Errorf("status = %d, body: %s", rec.Code, rec.Body.String())
			}
		})
	}
	if list, _ := env.mod.store.List(t.Context(), testUserID); len(list) != 0 {
		t.Errorf("stored = %+v", list)
	}
}

func (e handlerEnv) move(t *testing.T, id uuid.UUID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.serve(t, httptest.NewRequest(http.MethodPut, "/api/v1/purchases/"+id.String()+"/category", strings.NewReader(body)))
}

func TestMovePurchase(t *testing.T) {
	env := newHandlerEnv(t)
	ctx := t.Context()
	from, to := makeCategory("From"), makeCategory("To")
	mustCreateCategory(t, env.mod.categories, from)
	mustCreateCategory(t, env.mod.categories, to)
	p := makePurchase(from.ID, "GPU")
	p.UpdatedAt = p.UpdatedAt.Add(-time.Hour)
	mustCreatePurchase(t, env.mod.store, p)
	txnID := uuid.New()
	if err := env.engine.Update(func(txn *badger.Txn) error { return env.mod.store.AddLink(txn, testUserID, p.ID, txnID) }); err != nil {
		t.Fatal(err)
	}

	rec := env.move(t, p.ID, `{"categoryId":"`+to.ID.String()+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("move = %d %s", rec.Code, rec.Body.String())
	}
	moved := decode[Purchase](t, rec.Body)
	if moved.ID != p.ID || moved.CategoryID != to.ID || moved.ItemName != "GPU" || !moved.UpdatedAt.After(p.UpdatedAt) {
		t.Errorf("moved = %+v, want a later updatedAt than %v", moved, p.UpdatedAt)
	}
	if l, _ := env.mod.store.ListByCategory(ctx, testUserID, from.ID); len(l) != 0 {
		t.Errorf("old category lists %+v", l)
	}
	if l, _ := env.mod.store.ListByCategory(ctx, testUserID, to.ID); len(l) != 1 || !slices.Equal(l[0].LinkedTransactionIDs, []uuid.UUID{txnID}) {
		t.Errorf("new category lists %+v", l)
	}
	rec = env.move(t, p.ID, `{"categoryId":"`+to.ID.String()+`"}`)
	if same := decode[Purchase](t, rec.Body); rec.Code != http.StatusOK || !same.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Errorf("same category = %d %+v, want updatedAt %v", rec.Code, same, moved.UpdatedAt)
	}
	if stored, _ := env.mod.store.Get(ctx, testUserID, p.ID); !stored.UpdatedAt.Equal(moved.UpdatedAt) {
		t.Errorf("no-op changed updatedAt to %v", stored.UpdatedAt)
	}
}

func TestMovePurchase_Errors(t *testing.T) {
	env := newHandlerEnv(t)
	ctx := t.Context()
	cat := makeCategory("Cat")
	mustCreateCategory(t, env.mod.categories, cat)
	p := makePurchase(cat.ID, "GPU")
	mustCreatePurchase(t, env.mod.store, p)
	contractCat := categories.New(uuid.New(), categories.CategoryInput{Name: "Insurance"}, time.Now().UTC())
	if err := env.mod.categories.Create(ctx, testUserID, "contracts", contractCat); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		id   uuid.UUID
		body string
		want int
	}{
		"unknown purchase":   {uuid.New(), `{"categoryId":"` + cat.ID.String() + `"}`, http.StatusNotFound},
		"unknown category":   {p.ID, `{"categoryId":"` + uuid.NewString() + `"}`, http.StatusBadRequest},
		"contracts category": {p.ID, `{"categoryId":"` + contractCat.ID.String() + `"}`, http.StatusBadRequest},
		"no category":        {p.ID, `{}`, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			if rec := env.move(t, tc.id, tc.body); rec.Code != tc.want {
				t.Errorf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if got, _ := env.mod.store.Get(ctx, testUserID, p.ID); got.CategoryID != cat.ID {
		t.Errorf("category after failed moves = %s", got.CategoryID)
	}
}

func TestListPurchases_Pages(t *testing.T) {
	env := newHandlerEnv(t)
	cat, other := makeCategory("Cat"), makeCategory("Other")
	mustCreateCategory(t, env.mod.categories, cat)
	mustCreateCategory(t, env.mod.categories, other)
	add := func(categoryID uuid.UUID, id, name, date string) {
		p := makePurchase(categoryID, name)
		p.ID, p.PurchaseDate = uuid.MustParse(id), date
		mustCreatePurchase(t, env.mod.store, p)
	}
	add(cat.ID, "10000000-0000-4000-8000-000000000001", "undated", "")
	add(cat.ID, "30000000-0000-4000-8000-000000000003", "second same day", "2026-03-01")
	add(cat.ID, "20000000-0000-4000-8000-000000000002", "first same day", "2026-03-01")
	add(other.ID, "40000000-0000-4000-8000-000000000004", "newest", "2026-04-01")

	byCategory := "/api/v1/categories/" + cat.ID.String() + "/purchases"
	for _, tt := range []struct {
		path   string
		want   []string
		offset int
		total  int
	}{
		{"/api/v1/purchases?limit=2", []string{"newest", "first same day"}, 0, 4},
		{"/api/v1/purchases?limit=2&offset=2", []string{"second same day", "undated"}, 2, 4},
		{"/api/v1/purchases?limit=all", []string{"newest", "first same day", "second same day", "undated"}, 0, 4},
		{byCategory + "?limit=2", []string{"first same day", "second same day"}, 0, 3},
		{byCategory + "?limit=2&offset=2", []string{"undated"}, 2, 3},
		{byCategory + "?offset=9", []string{}, 3, 3},
	} {
		page := decode[httputil.Page[Purchase]](t, env.serve(t, httptest.NewRequest(http.MethodGet, tt.path, nil)).Body)
		names := make([]string, len(page.Items))
		for i, p := range page.Items {
			names[i] = p.ItemName
		}
		if page.Items == nil || !slices.Equal(names, tt.want) || page.Offset != tt.offset || page.Total != tt.total {
			t.Errorf("%s = %v (offset %d, total %d), want %v (offset %d, total %d)", tt.path, names, page.Offset, page.Total, tt.want, tt.offset, tt.total)
		}
	}
	for _, path := range []string{"/api/v1/purchases?limit=0", byCategory + "?offset=x"} {
		if rec := env.serve(t, httptest.NewRequest(http.MethodGet, path, nil)); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", path, rec.Code)
		}
	}
}
