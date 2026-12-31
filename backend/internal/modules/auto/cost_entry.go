package auto

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

// ListCostEntries pages the cost entries of a vehicle, newest first.
func (h *Handler) ListCostEntries(w http.ResponseWriter, r *http.Request) {
	vehicleID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid vehicle id")
	if !ok {
		return
	}
	req, err := httputil.PageQuery(r.URL.Query())
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}

	entries, err := h.store.ListCostEntries(r.Context(), middleware.GetUserID(r.Context()), vehicleID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	slices.SortFunc(entries, compareCostEntries)
	httputil.WriteJSON(h.logger, w, http.StatusOK, httputil.PageOf(entries, req))
}

// ListAllCostEntries lists the cost entries of all vehicles, newest first.
func (h *Handler) ListAllCostEntries(w http.ResponseWriter, r *http.Request) {
	entries, err := h.store.ListAllCostEntries(r.Context(), middleware.GetUserID(r.Context()))
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, entries)
}

// ImportCostEntries creates one cost entry of the vehicle per row of the
// uploaded JSON array (format in cost-import-spec.txt).
func (h *Handler) ImportCostEntries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := middleware.GetUserID(ctx)
	vehicleID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid vehicle id")
	if !ok {
		return
	}
	if _, err := h.store.GetVehicle(ctx, userID, vehicleID); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	entries, ok := httputil.ReadImportRows[CostEntryInput](h.logger, w, r)
	if !ok {
		return
	}
	result := httputil.ImportEach(entries, func(input CostEntryInput) error {
		if err := input.Validate(); err != nil {
			return err
		}
		if err := h.store.CreateCostEntry(ctx, userID, newCostEntry(uuid.New(), vehicleID, input, time.Now().UTC())); err != nil {
			return fmt.Errorf("failed to create cost entry: %w", err)
		}
		return nil
	})
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

func (h *Handler) CreateCostEntry(w http.ResponseWriter, r *http.Request) {
	vehicleID, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid vehicle id")
	if !ok {
		return
	}

	if _, err := h.store.GetVehicle(r.Context(), middleware.GetUserID(r.Context()), vehicleID); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[CostEntryInput](h.logger, w, r)
	if !ok {
		return
	}

	c := newCostEntry(uuid.New(), vehicleID, input, time.Now().UTC())

	if err := h.store.CreateCostEntry(r.Context(), middleware.GetUserID(r.Context()), c); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusCreated, c)
}

func (h *Handler) GetCostEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	c, err := h.store.GetCostEntry(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, c)
}

func (h *Handler) UpdateCostEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	existing, err := h.store.GetCostEntry(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	input, ok := httputil.Decode[CostEntryInput](h.logger, w, r)
	if !ok {
		return
	}

	existing.Apply(input, time.Now().UTC())

	if err := h.store.UpdateCostEntry(r.Context(), middleware.GetUserID(r.Context()), existing); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, existing)
}

func (h *Handler) DeleteCostEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid id")
	if !ok {
		return
	}

	if err := h.store.DeleteCostEntry(r.Context(), middleware.GetUserID(r.Context()), id); err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// newCostEntry builds the cost entry a create request stores; input must be
// validated.
func newCostEntry(id, vehicleID uuid.UUID, input CostEntryInput, now time.Time) CostEntry {
	c := CostEntry{ID: id, VehicleID: vehicleID, CreatedAt: now}
	c.Apply(input, now)
	return c
}
