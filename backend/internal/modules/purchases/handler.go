package purchases

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/categories"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

func (h *Handler) ListPurchases(w http.ResponseWriter, r *http.Request) {
	h.writePurchasePage(w, r, func() ([]Purchase, error) {
		return h.store.List(r.Context(), middleware.GetUserID(r.Context()))
	})
}

func (h *Handler) ListPurchasesByCategory(w http.ResponseWriter, r *http.Request) {
	catID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid category id")
	if !ok {
		return
	}
	h.writePurchasePage(w, r, func() ([]Purchase, error) {
		return h.store.ListByCategory(r.Context(), middleware.GetUserID(r.Context()), catID)
	})
}

// writePurchasePage answers a purchase list with the requested page, newest
// purchase first.
func (h *Handler) writePurchasePage(w http.ResponseWriter, r *http.Request, list func() ([]Purchase, error)) {
	req, err := httputil.PageQuery(r.URL.Query())
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	purchases, err := list()
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	slices.SortFunc(purchases, comparePurchases)
	httputil.WriteJSON(h.logger, w, http.StatusOK, httputil.PageOf(purchases, req))
}

func (h *Handler) CreatePurchaseInCategory(w http.ResponseWriter, r *http.Request) {
	catID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid category id")
	if !ok {
		return
	}

	if _, err := h.categories.Get(r.Context(), middleware.GetUserID(r.Context()), ModuleID, catID); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[PurchaseInput](h.logger, w, r)
	if !ok {
		return
	}

	p := newPurchase(uuid.New(), catID, input, time.Now().UTC())

	if err := h.store.Create(r.Context(), middleware.GetUserID(r.Context()), p); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusCreated, p)
}

func (h *Handler) GetPurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	p, err := h.store.Get(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, p)
}

func (h *Handler) UpdatePurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	existing, err := h.store.Get(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[PurchaseInput](h.logger, w, r)
	if !ok {
		return
	}

	existing.Apply(input, time.Now().UTC())

	if err := h.store.Update(r.Context(), middleware.GetUserID(r.Context()), existing); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, existing)
}

// MovePurchase moves a purchase into another category of the module (PUT
// /purchases/{id}/category); the same category is a no-op.
func (h *Handler) MovePurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}
	input, ok := httputil.Decode[categories.MoveInput](h.logger, w, r)
	if !ok {
		return
	}

	moved, err := h.store.MoveToCategory(r.Context(), middleware.GetUserID(r.Context()), id, input.CategoryID)
	if errors.Is(err, categories.ErrUnknownCategory) {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, moved)
}

func (h *Handler) DeletePurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	if err := h.store.Delete(r.Context(), middleware.GetUserID(r.Context()), id); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// newPurchase builds the purchase a create request stores; input must be
// validated.
func newPurchase(id, catID uuid.UUID, input PurchaseInput, now time.Time) Purchase {
	p := Purchase{ID: id, CategoryID: catID, CreatedAt: now}
	p.Apply(input, now)
	return p
}
