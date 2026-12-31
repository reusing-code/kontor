package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/middleware"
)

type ledgerTransferCandidatesResponse struct {
	Items []LedgerTransferCandidate `json:"items"`
}

type ledgerTransferLinkResponse struct {
	Transaction       LedgerTransaction  `json:"transaction"`
	PairedTransaction *LedgerTransaction `json:"pairedTransaction,omitempty"`
}

// filterQuery reads optional filter parameters; err names the first invalid
// one.
type filterQuery struct {
	values url.Values
	err    error
}

func (q *filterQuery) invalid(name string) {
	if q.err == nil {
		q.err = fmt.Errorf("invalid %s", name)
	}
}

func (q *filterQuery) oneOf(name string, allowed ...string) string {
	raw := q.values.Get(name)
	if raw != "" && !slices.Contains(allowed, raw) {
		q.invalid(name)
	}
	return raw
}

func (q *filterQuery) date(name string) string {
	raw := q.values.Get(name)
	if raw != "" {
		if _, err := time.Parse(time.DateOnly, raw); err != nil {
			q.invalid(name)
		}
	}
	return raw
}

// amount reads an absolute amount in minor units.
func (q *filterQuery) amount(name string) *int64 {
	raw := q.values.Get(name)
	if raw == "" {
		return nil
	}
	amount, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || amount < 0 {
		q.invalid(name)
	}
	return &amount
}

func (q *filterQuery) id(name string) *uuid.UUID {
	raw := q.values.Get(name)
	if raw == "" {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		q.invalid(name)
	}
	return &id
}

// transactionListQuery reads the page, the filters and the order both
// transaction lists take; an error names the invalid parameter.
func transactionListQuery(values url.Values) (LedgerTransactionListOptions, error) {
	page, err := httputil.PageQuery(values)
	if err != nil {
		return LedgerTransactionListOptions{}, err
	}
	q := &filterQuery{values: values}
	options := LedgerTransactionListOptions{
		CategoryID:    q.id("categoryId"),
		Uncategorized: q.oneOf("uncategorized", "true", "false") == "true",
		ReviewStatus:  q.oneOf("reviewStatus", LedgerTransactionReviewNeedsReview, LedgerTransactionReviewConfirmed),
		DateFrom:      q.date("dateFrom"),
		DateTo:        q.date("dateTo"),
		MinAbsMinor:   q.amount("minAmount"),
		MaxAbsMinor:   q.amount("maxAmount"),
		Direction:     q.oneOf("direction", LedgerDirectionIn, LedgerDirectionOut),
		Query:         strings.TrimSpace(values.Get("q")),
		Sort:          q.oneOf("sort", LedgerSortDate, LedgerSortDateAsc, LedgerSortAmount, LedgerSortAmountAsc, LedgerSortCounterparty),
		Page:          page,
	}
	return options, q.err
}

// ListAllLedgerTransactions pages the matching transactions of all accounts;
// repeated accountId parameters narrow it to those accounts.
func (h *Handler) ListAllLedgerTransactions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	options, err := transactionListQuery(query)
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	for _, raw := range query["accountId"] {
		id, err := uuid.Parse(raw)
		if err != nil {
			httputil.Error(h.logger, w, http.StatusBadRequest, "invalid accountId")
			return
		}
		options.AccountIDs = append(options.AccountIDs, id)
	}
	page, err := h.store.ListLedgerTransactionsFiltered(r.Context(), middleware.GetUserID(r.Context()), options)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, page)
}

func (h *Handler) GetLedgerTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	ledgerTxn, err := h.store.GetLedgerTransaction(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTxn)
}

func (h *Handler) UpdateLedgerTransactionDetails(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	var input LedgerTransactionDetailsInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	ledgerTxn, err := h.store.UpdateLedgerTransactionDetails(r.Context(), middleware.GetUserID(r.Context()), id, input)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTxn)
}

func (h *Handler) DeleteLedgerTransaction(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	userID := middleware.GetUserID(r.Context())
	if err := h.store.DeleteLedgerTransaction(r.Context(), userID, id); err != nil {
		h.storeError(w, err)
		return
	}
	h.logger.Info("ledger transaction deleted", "user_id", userID, "transaction_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// SetLedgerTransactionSplits replaces the parts of a transaction
// (`{splits: [...]}`, an empty list removes the split).
func (h *Handler) SetLedgerTransactionSplits(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	var input LedgerTransactionSplitsInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	ledgerTxn, err := h.store.SetLedgerTransactionSplits(r.Context(), middleware.GetUserID(r.Context()), id, input.Splits)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTxn)
}

// ErrTargetModuleDisabled means the module that owns a reference target is
// disabled for the user.
var ErrTargetModuleDisabled = errors.New("target module is disabled")

var referenceModules = map[string]string{
	LedgerReferenceContract: "contracts",
	LedgerReferencePurchase: "purchases",
	LedgerReferenceVehicle:  "auto",
	LedgerReferenceCost:     "auto",
}

func writeModuleDisabled(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error(), "code": "module_disabled"})
}

// linkReference adds one reference after checking that the target's module
// is enabled for the user; added is false when it was already there.
func (h *Handler) linkReference(ctx context.Context, userID string, txnID uuid.UUID, ref LedgerTransactionReference) (LedgerTransaction, bool, error) {
	moduleID := referenceModules[ref.Type]
	if h.enabled != nil && moduleID != "" {
		enabled, err := h.enabled.ModuleEnabled(ctx, userID, moduleID)
		if err != nil {
			return LedgerTransaction{}, false, err
		}
		if !enabled {
			return LedgerTransaction{}, false, fmt.Errorf("%w: the %s module is disabled", ErrTargetModuleDisabled, moduleID)
		}
	}
	return h.store.AddLedgerTransactionReference(ctx, userID, txnID, ref)
}

func (h *Handler) AddLedgerTransactionReference(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	var input LedgerTransactionReferenceInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	ledgerTxn, _, err := h.linkReference(r.Context(), middleware.GetUserID(r.Context()),
		id, LedgerTransactionReference(input))
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTxn)
}

// RemoveLedgerTransactionReference removes one reference. It works for a
// disabled target module too: the user must be able to drop a link the UI
// still shows.
func (h *Handler) RemoveLedgerTransactionReference(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	targetID, err := uuid.Parse(r.PathValue("targetId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid targetId")
		return
	}
	input := LedgerTransactionReferenceInput{Type: r.PathValue("type"), TargetID: targetID}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	ledgerTxn, err := h.store.RemoveLedgerTransactionReference(r.Context(), middleware.GetUserID(r.Context()), id, LedgerTransactionReference(input))
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTxn)
}

func (h *Handler) ListLedgerTransferCandidates(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	result, err := h.store.ListLedgerTransferCandidates(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTransferCandidatesResponse(result))
}

func (h *Handler) LinkLedgerTransfer(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	var input LedgerTransferLinkInput
	if err := httputil.ReadJSON(r, &input); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return
	}
	if err := input.Validate(); err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := h.store.LinkLedgerTransfer(r.Context(), middleware.GetUserID(r.Context()), id, input)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTransferLinkResponse{Transaction: result.Transaction, PairedTransaction: &result.PairedTransaction})
}

func (h *Handler) UnlinkLedgerTransfer(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("transactionId"))
	if err != nil {
		httputil.Error(h.logger, w, http.StatusBadRequest, "invalid transactionId")
		return
	}
	result, err := h.store.UnlinkLedgerTransfer(r.Context(), middleware.GetUserID(r.Context()), id)
	if err != nil {
		h.storeError(w, err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, ledgerTransferLinkResponse(result))
}
