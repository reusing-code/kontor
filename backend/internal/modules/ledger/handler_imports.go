package ledger

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

// maxLedgerImportBytes caps the whole multipart request of a CSV preview.
const maxLedgerImportBytes = 10 << 20

// commitImportTimeout bounds a commit that is not cancelled with the client; an
// interrupted one continues when it is repeated.
const commitImportTimeout = 5 * time.Minute

func (h *Handler) LedgerImportPreview(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	httputil.LimitBody(w, r, maxLedgerImportBytes)
	if err := r.ParseMultipartForm(maxLedgerImportBytes); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid multipart form")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "missing file field")
		return
	}
	defer file.Close()

	sourceType := SourceType(r.FormValue("sourceType"))
	if sourceType == "" {
		httputil.Error(h.logger, w, http.StatusBadRequest, "sourceType is required")
		return
	}

	result, err := h.ledgerImport.Preview(r.Context(), PreviewRequest{
		File:       file,
		Filename:   header.Filename,
		SourceType: sourceType,
		AccountID:  r.FormValue("accountId"),
		UserID:     userID,
	})
	if err != nil {
		h.importError(w, err)
		return
	}

	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

type ledgerCommitBody struct {
	AccountID  string              `json:"accountId,omitempty"`
	NewAccount *LedgerAccountInput `json:"newAccount,omitempty"`
}

func (h *Handler) LedgerImportCommit(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	previewID := r.PathValue("previewId")
	if previewID == "" {
		httputil.Error(h.logger, w, http.StatusBadRequest, "previewId is required")
		return
	}

	var body ledgerCommitBody
	if r.Body != nil && r.ContentLength > 0 {
		if err := httputil.ReadJSON(r, &body); err != nil {
			if httputil.IsTooLarge(err) {
				httputil.TooLarge(h.logger, w)
				return
			}
			httputil.Error(h.logger, w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
	}
	if body.AccountID != "" && body.NewAccount != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "accountId and newAccount are mutually exclusive")
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), commitImportTimeout)
	defer cancel()
	result, err := h.ledgerImport.Commit(ctx, CommitRequest{
		PreviewID:  previewID,
		AccountID:  body.AccountID,
		NewAccount: body.NewAccount,
		UserID:     userID,
	})
	if err != nil {
		h.importError(w, err)
		return
	}

	h.afterImport(userID)
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

func (h *Handler) ListLedgerImports(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())

	imports, err := h.store.ListLedgerImports(r.Context(), userID)
	if err != nil {
		h.storeError(w, err)
		return
	}

	httputil.WriteJSON(h.logger, w, http.StatusOK, imports)
}

func (h *Handler) importID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("importId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid importId")
		return uuid.Nil, false
	}
	return id, true
}

func (h *Handler) GetLedgerImportDeleteSummary(w http.ResponseWriter, r *http.Request) {
	id, ok := h.importID(w, r)
	if !ok {
		return
	}
	summary, err := h.store.LedgerImportDeleteSummary(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.importError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, summary)
}

func (h *Handler) UndoLedgerImport(w http.ResponseWriter, r *http.Request) {
	id, ok := h.importID(w, r)
	if !ok {
		return
	}
	userID := middleware.GetUserID(r.Context())
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), deleteAccountTimeout)
	defer cancel()
	if err := h.store.UndoLedgerImport(ctx, userID, id); err != nil {
		h.importError(w, err)
		return
	}
	h.logger.Info("ledger import undone", "user_id", userID, "import_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// importError answers a failed preview, commit or undo: problems with the
// request or the file get 400 with their message, an import that is running,
// incomplete or undone and a bank sync 409 with a code, everything else
// (missing preview, account or batch, duplicate file, store failures) goes
// through storeError.
func (h *Handler) importError(w http.ResponseWriter, err error) {
	if _, ok := errors.AsType[importInputError](err); ok {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	code := ""
	switch {
	case errors.Is(err, ErrLedgerImportIncomplete):
		code = "import_incomplete"
	case errors.Is(err, ErrLedgerImportRunning):
		code = "import_running"
	case errors.Is(err, ErrLedgerImportUndone):
		code = "import_undone"
	case errors.Is(err, ErrLedgerImportBankSync):
		code = "bank_sync_batch"
	default:
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusConflict, map[string]string{"error": err.Error(), "code": code})
}
