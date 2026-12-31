package contracts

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

func (h *Handler) ListContracts(w http.ResponseWriter, r *http.Request) {
	h.writeContractPage(w, r, func() ([]Contract, error) {
		return h.store.List(r.Context(), middleware.GetUserID(r.Context()))
	})
}

func (h *Handler) ListContractsByCategory(w http.ResponseWriter, r *http.Request) {
	catID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid category id")
	if !ok {
		return
	}
	h.writeContractPage(w, r, func() ([]Contract, error) {
		return h.store.ListByCategory(r.Context(), middleware.GetUserID(r.Context()), catID)
	})
}

// writeContractPage answers a contract list with the requested page, sorted
// by name.
func (h *Handler) writeContractPage(w http.ResponseWriter, r *http.Request, list func() ([]Contract, error)) {
	req, err := httputil.PageQuery(r.URL.Query())
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	contracts, err := list()
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	slices.SortFunc(contracts, compareContracts)
	page := httputil.PageOf(contracts, req)
	httputil.WriteJSON(h.logger, w, http.StatusOK, httputil.Page[contractView]{
		Items: newContractViews(page.Items), Offset: page.Offset, Total: page.Total,
	})
}

func (h *Handler) CreateContractInCategory(w http.ResponseWriter, r *http.Request) {
	catID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid category id")
	if !ok {
		return
	}

	if _, err := h.categories.Get(r.Context(), middleware.GetUserID(r.Context()), ModuleID, catID); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[ContractInput](h.logger, w, r)
	if !ok {
		return
	}

	con := newContract(uuid.New(), catID, input, time.Now().UTC())

	if err := h.store.Create(r.Context(), middleware.GetUserID(r.Context()), con); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusCreated, newContractView(con))
}

func (h *Handler) GetContract(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	con, err := h.store.Get(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, newContractView(con))
}

func (h *Handler) UpdateContract(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	existing, err := h.store.Get(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[ContractInput](h.logger, w, r)
	if !ok {
		return
	}

	existing.Apply(input, time.Now().UTC())

	if err := h.store.Update(r.Context(), middleware.GetUserID(r.Context()), existing); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, newContractView(existing))
}

// MoveContract moves a contract into another category of the module (PUT
// /contracts/{id}/category); the same category is a no-op.
func (h *Handler) MoveContract(w http.ResponseWriter, r *http.Request) {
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
	httputil.WriteJSON(h.logger, w, http.StatusOK, newContractView(moved))
}

func (h *Handler) DeleteContract(w http.ResponseWriter, r *http.Request) {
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

// newContract builds the contract a create request stores; input must be
// validated.
func newContract(id, catID uuid.UUID, input ContractInput, now time.Time) Contract {
	c := Contract{ID: id, CategoryID: catID, CreatedAt: now}
	c.Apply(input, now)
	return c
}
