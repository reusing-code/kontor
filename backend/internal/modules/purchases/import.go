package purchases

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

type purchaseImportEntry struct {
	Category string `json:"category"`
	PurchaseInput
}

// ImportPurchases creates one purchase per row of the uploaded JSON array
// (format in purchase-import-spec.txt); see the contract import.
func (h *Handler) ImportPurchases(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := middleware.GetUserID(ctx)

	entries, ok := httputil.ReadImportRows[purchaseImportEntry](h.logger, w, r)
	if !ok {
		return
	}
	lookup, err := h.categories.NewImportLookup(ctx, userID, ModuleID)
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}

	result := httputil.ImportEach(entries, func(entry purchaseImportEntry) error {
		if entry.Category == "" {
			return errors.New("category is required")
		}
		if err := entry.PurchaseInput.Validate(); err != nil {
			return err
		}
		now := time.Now().UTC()
		catID, err := lookup.Resolve(ctx, entry.Category, now)
		if err != nil {
			return err
		}
		if err := h.store.Create(ctx, userID, newPurchase(uuid.New(), catID, entry.PurchaseInput, now)); err != nil {
			return fmt.Errorf("failed to create purchase: %w", err)
		}
		return nil
	})
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}
