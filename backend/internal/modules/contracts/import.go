package contracts

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

type contractImportEntry struct {
	Category string `json:"category"`
	ContractInput
}

const maxImportBytes = httputil.MaxItemImportBytes

type (
	importResult = httputil.ImportResult
	importError  = httputil.ImportRowError
)

func (h *Handler) ImportContracts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := middleware.GetUserID(ctx)

	entries, ok := httputil.ReadImportRows[contractImportEntry](h.logger, w, r)
	if !ok {
		return
	}
	lookup, err := h.categories.NewImportLookup(ctx, userID, ModuleID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	result := httputil.ImportEach(entries, func(entry contractImportEntry) error {
		if entry.Category == "" {
			return errors.New("category is required")
		}
		if err := entry.ContractInput.Validate(); err != nil {
			return err
		}
		now := time.Now().UTC()
		catID, err := lookup.Resolve(ctx, entry.Category, now)
		if err != nil {
			return err
		}
		if err := h.store.Create(ctx, userID, newContract(uuid.New(), catID, entry.ContractInput, now)); err != nil {
			return fmt.Errorf("failed to create contract: %w", err)
		}
		return nil
	})
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}
