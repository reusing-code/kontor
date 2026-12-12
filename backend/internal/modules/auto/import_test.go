package auto

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
)

func (e handlerEnv) importCosts(t *testing.T, vehicleID uuid.UUID, content string) *httptest.ResponseRecorder {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "costs.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(content))
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/vehicles/"+vehicleID.String()+"/costs/import", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func TestHandler_ImportCostEntries(t *testing.T) {
	env := newHandlerEnv(t)
	vehicle := decode[Vehicle](t, env.do(t, "POST", "/api/v1/vehicles", map[string]any{"name": "V"}))

	rec := env.importCosts(t, vehicle.ID, `[
		{"type": "fuel", "amount": 60.5, "date": "2026-09-20", "mileage": 42100},
		{"type": "mileage", "date": "2026-09-21"},
		{"type": "service", "description": "Inspection", "amount": 250, "date": "2026-09-15"},
		{"type": "wash", "date": "2026-09-22"}
	]`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", rec.Code, rec.Body.String())
	}
	res := decode[httputil.ImportResult](t, rec)
	want := []httputil.ImportRowError{
		{Row: 2, Error: "mileage is required for mileage entries"},
		{Row: 4, Error: "invalid cost type"},
	}
	if res.Created != 2 || !slices.Equal(res.Errors, want) {
		t.Errorf("result = %+v", res)
	}

	list, err := env.mod.store.ListCostEntries(t.Context(), storeUser, vehicle.ID)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(list, compareCostEntries)
	if len(list) != 2 || list[0].Type != CostTypeFuel || *list[0].Mileage != 42100 ||
		list[1].Description != "Inspection" || list[1].VehicleID != vehicle.ID {
		t.Errorf("stored = %+v", list)
	}
}

func TestHandler_ImportCostEntries_Errors(t *testing.T) {
	env := newHandlerEnv(t)
	if rec := env.importCosts(t, uuid.New(), `[{"type": "fuel", "date": "2026-09-20"}]`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown vehicle = %d %s", rec.Code, rec.Body.String())
	}
	vehicle := decode[Vehicle](t, env.do(t, "POST", "/api/v1/vehicles", map[string]any{"name": "V"}))
	if rec := env.importCosts(t, vehicle.ID, `{}`); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid JSON") {
		t.Errorf("invalid JSON = %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.do(t, "POST", "/api/v1/vehicles/"+vehicle.ID.String()+"/costs/import", "[]"); rec.Code != http.StatusBadRequest {
		t.Errorf("not multipart = %d %s", rec.Code, rec.Body.String())
	}
	if list, _ := env.mod.store.ListAllCostEntries(t.Context(), storeUser); len(list) != 0 {
		t.Errorf("stored = %+v", list)
	}
}

func TestHandler_ListAllCostEntries(t *testing.T) {
	env := newHandlerEnv(t)
	rec := env.do(t, "GET", "/api/v1/costs", nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty list = %d %q", rec.Code, rec.Body.String())
	}

	v1 := decode[Vehicle](t, env.do(t, "POST", "/api/v1/vehicles", map[string]any{"name": "V1"}))
	v2 := decode[Vehicle](t, env.do(t, "POST", "/api/v1/vehicles", map[string]any{"name": "V2"}))
	create := func(v Vehicle, date string) CostEntry {
		rec := env.do(t, "POST", "/api/v1/vehicles/"+v.ID.String()+"/costs", map[string]any{"type": "fuel", "date": date})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
		}
		return decode[CostEntry](t, rec)
	}
	a := create(v1, "2026-01-10")
	b := create(v2, "2026-03-01")
	c := create(v1, "2026-03-01")
	d := create(v2, "2025-12-31")

	rec = env.do(t, "GET", "/api/v1/costs", nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
		t.Fatalf("list = %d %q", rec.Code, rec.Body.String())
	}
	ids := func(entries []CostEntry) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.ID)
		}
		return out
	}
	first, second := b, c
	if c.ID.String() < b.ID.String() {
		first, second = c, b
	}
	if got, want := ids(decode[[]CostEntry](t, rec)), []uuid.UUID{first.ID, second.ID, a.ID, d.ID}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}

	if err := env.mod.store.DeleteVehicle(t.Context(), storeUser, v1.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := ids(decode[[]CostEntry](t, env.do(t, "GET", "/api/v1/costs", nil))), []uuid.UUID{b.ID, d.ID}; !slices.Equal(got, want) {
		t.Errorf("after DeleteVehicle = %v, want %v", got, want)
	}
}
