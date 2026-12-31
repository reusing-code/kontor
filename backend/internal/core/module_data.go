package core

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
	"github.com/reusing-code/kontor/backend/internal/module"
)

// dataRunTimeout bounds an import or a wipe. Neither is cancelled with the
// client, which would leave a part of the data.
const dataRunTimeout = 10 * time.Minute

// startDataRun reserves the user's data for an import or a wipe; ok is false
// after a 409 when another one is running. done ends the reservation.
func (h *Handler) startDataRun(w http.ResponseWriter, userID string) (done func(), ok bool) {
	if _, running := h.dataRuns.LoadOrStore(userID, struct{}{}); running {
		httputil.WriteJSON(h.logger, w, http.StatusConflict, map[string]string{
			"error": "an import or deletion of your data is still running", "code": "data_run_active",
		})
		return nil, false
	}
	return func() { h.dataRuns.Delete(userID) }, true
}

// DeleteModuleData deletes everything the user has in one module, enabled or
// not, and seeds its defaults again. A failure leaves a part; the request can
// be repeated.
func (h *Handler) DeleteModuleData(w http.ResponseWriter, r *http.Request) {
	m, ok := h.registry.Get(r.PathValue("module"))
	if !ok {
		httputil.Error(h.logger, w, http.StatusNotFound, "unknown module")
		return
	}
	userID := middleware.GetUserID(r.Context())
	done, ok := h.startDataRun(w, userID)
	if !ok {
		return
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dataRunTimeout)
	defer cancel()

	err := h.deleteModuleData(ctx, userID, m)
	var blocked *module.BlockedError
	if errors.As(err, &blocked) {
		httputil.WriteJSON(h.logger, w, http.StatusConflict, map[string]string{"error": blocked.Message, "code": blocked.Code})
		return
	}
	if err != nil {
		httputil.StoreError(h.logger, w, err)
		return
	}
	h.logger.Info("module data deleted", "userId", userID, "module", m.ID())
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) deleteModuleData(ctx context.Context, userID string, m module.Module) error {
	if err := m.DeleteData(ctx, userID); err != nil {
		return err
	}
	for _, other := range h.registry.All() {
		if other.ID() == m.ID() {
			continue
		}
		if err := other.PruneDeadLinks(ctx, userID, module.NewImportResult()); err != nil {
			return err
		}
	}
	return m.Seed(ctx, userID)
}
