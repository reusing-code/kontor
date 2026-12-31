package ledger

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/reusing-code/kontor/backend/internal/httputil"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/cryptoutil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

func (h *Handler) ListLedgerEmailAccounts(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	accounts, err := h.store.ListLedgerEmailAccounts(r.Context(), userID)
	if err != nil {
		h.storeError(w, err)
		return
	}
	items := make([]ledgerEmailAccountView, len(accounts))
	for i, account := range accounts {
		if items[i], err = h.emailAccountView(r.Context(), userID, account); err != nil {
			h.storeError(w, err)
			return
		}
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, items)
}

func (h *Handler) emailAccountView(ctx context.Context, userID string, account LedgerEmailAccount) (ledgerEmailAccountView, error) {
	givenUp, err := h.store.CountLedgerEmailGivenUp(ctx, userID, account.ID)
	return ledgerEmailAccountView{LedgerEmailAccount: account, MailboxActionsGivenUp: givenUp}, err
}

func (h *Handler) writeEmailAccount(w http.ResponseWriter, r *http.Request, status int, account LedgerEmailAccount) {
	view, err := h.emailAccountView(r.Context(), middleware.GetUserID(r.Context()), account)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, status, view)
}

func (h *Handler) CreateLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	if len(h.encryptionKey) == 0 {
		httputil.Error(h.logger, w, http.StatusInternalServerError, "ENCRYPTION_KEY is not configured")
		return
	}
	var input LedgerEmailAccountInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	encryptedPassword, err := cryptoutil.EncryptString(input.Password, h.encryptionKey)
	if err != nil {
		httputil.Error(h.logger, w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC()
	account := LedgerEmailAccount{
		ID:                uuid.New(),
		Name:              input.Name,
		IMAPHost:          input.IMAPHost,
		IMAPPort:          input.IMAPPort,
		Username:          input.Username,
		EncryptedPassword: encryptedPassword,
		Security:          input.Security,
		Folder:            input.Folder,
		ScanSince:         input.ScanSince,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	input.apply(&account)
	if err := h.store.CreateLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), account); err != nil {
		h.storeError(w, err)
		return
	}
	h.writeEmailAccount(w, r, http.StatusCreated, account)
}

func (h *Handler) GetLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	item, err := h.store.GetLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	h.writeEmailAccount(w, r, http.StatusOK, item)
}

func (h *Handler) UpdateLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	var input LedgerEmailAccountUpdateInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	encryptedPassword := ""
	if input.Password != nil && *input.Password != "" {
		if len(h.encryptionKey) == 0 {
			httputil.Error(h.logger, w, http.StatusInternalServerError, "ENCRYPTION_KEY is not configured")
			return
		}
		encrypted, err := cryptoutil.EncryptString(*input.Password, h.encryptionKey)
		if err != nil {
			httputil.Error(h.logger, w, http.StatusInternalServerError, err.Error())
			return
		}
		encryptedPassword = encrypted
	}
	existing, err := h.store.ModifyLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), id, func(a *LedgerEmailAccount) {
		before := *a
		a.Name = input.Name
		a.IMAPHost = input.IMAPHost
		a.IMAPPort = input.IMAPPort
		a.Username = input.Username
		a.Security = input.Security
		a.Folder = input.Folder
		input.EmailProcessedActions.apply(a)
		a.ScanSince = input.ScanSince
		if encryptedPassword != "" {
			a.EncryptedPassword = encryptedPassword
		}
		switch {
		case before.needsRescan(*a):
			a.resetScanAnchor()
		case before.Security != a.Security || encryptedPassword != "":
			// may fix a failed scan
			a.makeDue()
		}
		a.UpdatedAt = time.Now().UTC()
	})
	if err != nil {
		h.storeError(w, err)
		return
	}
	h.writeEmailAccount(w, r, http.StatusOK, existing)
}

// RetryLedgerEmailMailboxActions tries the refused mailbox actions of an
// account again in the background (202 with the account).
func (h *Handler) RetryLedgerEmailMailboxActions(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	userID := middleware.GetUserID(r.Context())
	if err := h.ledgerEmail.RetryMailboxActions(r.Context(), userID, id); err != nil {
		h.storeError(w, err)
		return
	}
	account, err := h.store.GetLedgerEmailAccount(r.Context(), userID, id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	h.writeEmailAccount(w, r, http.StatusAccepted, account)
}

func (h *Handler) DeleteLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	if err := h.store.DeleteLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), id); err != nil {
		h.storeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) TestLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	if len(h.encryptionKey) == 0 {
		httputil.Error(h.logger, w, http.StatusInternalServerError, "ENCRYPTION_KEY is not configured")
		return
	}
	account, err := h.store.GetLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	if account.EncryptedPassword == "" {
		httputil.Error(h.logger, w, http.StatusConflict, ErrEmailPasswordMissing.Error())
		return
	}
	password, err := accountPassword(account, h.encryptionKey)
	if err != nil {
		httputil.Error(h.logger, w, http.StatusInternalServerError, "could not decrypt stored email password")
		return
	}
	// The server's text and dial errors are neither returned nor logged.
	switch err := h.ledgerEmail.TestConnection(account, password); {
	case h.emailSecurityError(w, err):
		return
	case errors.Is(err, ErrIMAPLogin):
		h.emailFolderError(w, http.StatusBadGateway, "imap_login_failed", "the mail server refused the login")
		return
	case errors.Is(err, ErrIMAPFolder):
		h.emailFolderError(w, http.StatusBadGateway, "imap_folder_failed", "the mail server could not open the folder")
		return
	case err != nil:
		h.logger.Warn("testing imap connection failed", "accountID", account.ID)
		h.emailFolderError(w, http.StatusBadGateway, "imap_unavailable", "could not connect to the mail server")
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) emailFolderError(w http.ResponseWriter, status int, code, msg string) {
	httputil.WriteJSON(h.logger, w, status, map[string]string{"error": msg, "code": code})
}

// emailSecurityError answers the failures of the connection's security mode
// and reports whether err was one.
func (h *Handler) emailSecurityError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, ErrIMAPLoginDisabled):
		h.emailFolderError(w, http.StatusBadGateway, "imap_login_disabled", "the mail server does not allow a login on this connection; use TLS or STARTTLS")
	case errors.Is(err, ErrIMAPStartTLSUnavailable):
		h.emailFolderError(w, http.StatusBadGateway, "imap_starttls_unavailable", "the mail server does not offer STARTTLS")
	default:
		return false
	}
	return true
}

// ListLedgerEmailFolders lists the IMAP folders of a connection that may not
// be saved yet. IMAP server text never reaches the client or the log.
func (h *Handler) ListLedgerEmailFolders(w http.ResponseWriter, r *http.Request) {
	var input LedgerEmailFoldersInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	password := input.Password
	if password == "" {
		if input.AccountID == nil {
			h.emailFolderError(w, http.StatusConflict, "password_missing", "enter the password to list the folders")
			return
		}
		account, err := h.store.GetLedgerEmailAccount(r.Context(), middleware.GetUserID(r.Context()), *input.AccountID)
		if err != nil {
			h.storeError(w, err)
			return
		}
		if account.EncryptedPassword == "" {
			h.emailFolderError(w, http.StatusConflict, "password_missing", ErrEmailPasswordMissing.Error())
			return
		}
		if len(h.encryptionKey) == 0 {
			httputil.Error(h.logger, w, http.StatusInternalServerError, "ENCRYPTION_KEY is not configured")
			return
		}
		password, err = accountPassword(account, h.encryptionKey)
		if err != nil {
			httputil.Error(h.logger, w, http.StatusInternalServerError, "could not decrypt stored email password")
			return
		}
	}
	folders, err := h.ledgerEmail.ListFolders(LedgerEmailAccount{
		IMAPHost: input.IMAPHost,
		IMAPPort: input.IMAPPort,
		Username: input.Username,
		Security: input.Security,
	}, password)
	switch {
	case h.emailSecurityError(w, err):
	case errors.Is(err, ErrIMAPLogin):
		h.emailFolderError(w, http.StatusBadGateway, "imap_login_failed", "the mail server refused the login")
	case err != nil:
		h.logger.Warn("listing imap folders failed")
		h.emailFolderError(w, http.StatusBadGateway, "imap_unavailable", "could not list the folders of the mail server")
	default:
		httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"folders": folders})
	}
}

func (h *Handler) ListLedgerEmailOrders(w http.ResponseWriter, r *http.Request) {
	userID := middleware.GetUserID(r.Context())
	accountIDStr := r.URL.Query().Get("emailAccountId")
	status := r.URL.Query().Get("status")
	var (
		items []LedgerEmailOrder
		err   error
	)
	if accountIDStr != "" {
		accountID, parseErr := uuid.Parse(accountIDStr)
		if parseErr != nil {
			httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
			return
		}
		items, err = h.store.ListLedgerEmailOrdersByAccount(r.Context(), userID, accountID)
	} else {
		items, err = h.store.ListLedgerEmailOrders(r.Context(), userID)
	}
	if err != nil {
		h.storeError(w, err)
		return
	}
	if status != "" {
		filtered := make([]LedgerEmailOrder, 0, len(items))
		for _, item := range items {
			if item.MatchStatus == status {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, items)
}

func (h *Handler) GetLedgerEmailOrder(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailOrderId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailOrderId")
		return
	}
	item, err := h.store.GetLedgerEmailOrder(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, item)
}

const maxLedgerEmailOrderCandidateAfterDays = 365

func (h *Handler) ListLedgerEmailOrderCandidates(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailOrderId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailOrderId")
		return
	}
	afterDays := 0
	if raw := r.URL.Query().Get("afterDays"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxLedgerEmailOrderCandidateAfterDays {
			httputil.Error(h.logger, w, http.StatusBadRequest, "invalid afterDays")
			return
		}
		afterDays = parsed
	}
	result, err := h.ledgerEmail.ListOrderCandidates(r.Context(), middleware.GetUserID(r.Context()), id, afterDays)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

func (h *Handler) LinkLedgerEmailOrder(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailOrderId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailOrderId")
		return
	}
	var input LedgerEmailOrderLinkInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := h.store.LinkLedgerEmailOrder(r.Context(), middleware.GetUserID(r.Context()), id, input)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, item)
}

func (h *Handler) RejectLedgerEmailOrder(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailOrderId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailOrderId")
		return
	}
	item, err := h.store.RejectLedgerEmailOrder(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, item)
}

func (h *Handler) scanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrEmailFolderMissing):
		httputil.Error(h.logger, w, http.StatusConflict, "no folder to scan; edit the account and choose a folder")
	case errors.Is(err, ErrEmailScanRunning):
		httputil.Error(h.logger, w, http.StatusConflict, ErrEmailScanRunning.Error())
	case errors.Is(err, ErrEmailLLMDisabled):
		httputil.Error(h.logger, w, http.StatusConflict, ErrEmailLLMDisabled.Error())
	case errors.Is(err, ErrEmailPasswordMissing):
		httputil.Error(h.logger, w, http.StatusConflict, ErrEmailPasswordMissing.Error())
	case errors.Is(err, ErrIMAP):
		httputil.Error(h.logger, w, http.StatusBadGateway, imapFailureText)
	default:
		h.storeError(w, err)
	}
}

func (h *Handler) GetLedgerEmailScanStatus(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	userID := middleware.GetUserID(r.Context())
	if _, err := h.store.GetLedgerEmailAccount(r.Context(), userID, id); err != nil {
		h.storeError(w, err)
		return
	}
	status, err := h.ledgerEmail.ScanStatus(r.Context(), userID, id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, status)
}

// ScanLedgerEmailAccount starts an IMAP scan as a background job (202 with
// its status) or, for a multipart upload, processes the uploaded messages
// within the request.
func (h *Handler) ScanLedgerEmailAccount(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("emailAccountId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid emailAccountId")
		return
	}
	userID := middleware.GetUserID(r.Context())
	account, err := h.store.GetLedgerEmailAccount(r.Context(), userID, id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	if strings.HasPrefix(strings.TrimSpace(r.Header.Get("Content-Type")), "multipart/form-data") {
		h.scanUploadedLedgerEmails(w, r, userID, account)
		return
	}
	if err := h.ledgerEmail.CanScan(account, true); err != nil {
		h.scanError(w, err)
		return
	}
	if len(h.encryptionKey) == 0 {
		httputil.Error(h.logger, w, http.StatusInternalServerError, "ENCRYPTION_KEY is not configured")
		return
	}
	status, err := h.ledgerEmail.StartScan(userID, account, h.encryptionKey)
	if err != nil {
		h.scanError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusAccepted, status)
}

// maxEmailUploadBytes caps the whole multipart request of an .eml upload;
// a single message is refused above 25 MB anyway.
const maxEmailUploadBytes = 64 << 20

func (h *Handler) scanUploadedLedgerEmails(w http.ResponseWriter, r *http.Request, userID string, account LedgerEmailAccount) {
	if err := h.ledgerEmail.CanScan(account, false); err != nil {
		h.scanError(w, err)
		return
	}
	httputil.LimitBody(w, r, maxEmailUploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid multipart form")
		return
	}
	files := r.MultipartForm.File["files"]
	if len(files) == 0 {
		httputil.Error(h.logger, w, http.StatusBadRequest, "missing files field")
		return
	}
	uploads := make([]UploadedMessage, 0, len(files))
	for _, header := range files {
		file, err := header.Open()
		if err != nil {
			httputil.Error(h.logger, w, http.StatusBadRequest, "could not open uploaded file")
			return
		}
		data, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			httputil.Error(h.logger, w, http.StatusBadRequest, "could not read uploaded file")
			return
		}
		uploads = append(uploads, UploadedMessage{Filename: header.Filename, Reader: bytes.NewReader(data)})
	}
	// The LLM calls can take minutes: the processing is not tied to the
	// request, so it finishes even when the client or a proxy gives up waiting.
	scanCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), emailScanTimeout)
	defer cancel()
	result, err := h.ledgerEmail.ScanUploadedMessages(scanCtx, userID, account, uploads)
	switch {
	case scanTimedOut(scanCtx, err):
		result.Partial = true
		result.Warnings = append(result.Warnings, scanTimeLimitWarning)
	case err != nil:
		h.scanError(w, err)
		return
	}
	// Uploads scan no mailbox, so they never move the lookback start.
	state := LedgerEmailScanState{Status: manualScanStatus(account.Folder, true, result)}
	if err := h.store.SetLedgerEmailAccountScanState(r.Context(), userID, account.ID, state); err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, result)
}

// ListLedgerEmailLinks returns the emails an entity was created from.
func (h *Handler) ListLedgerEmailLinks(w http.ResponseWriter, r *http.Request) {
	entityType := r.PathValue("entityType")
	if !ValidEmailLinkEntityType(entityType) {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid entityType")
		return
	}
	entityID, err := uuid.Parse(r.PathValue("entityId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid entityId")
		return
	}
	links, err := h.store.ListLedgerEmailLinks(r.Context(), middleware.GetUserID(r.Context()), entityType, entityID.String())
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, links)
}
