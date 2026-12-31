package ledger

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/core"
	"github.com/reusing-code/kontor/backend/internal/cryptoutil"
	"github.com/reusing-code/kontor/backend/internal/drafts"
	"github.com/reusing-code/kontor/backend/internal/enablebanking"
	"github.com/reusing-code/kontor/backend/internal/extraction"
	"github.com/reusing-code/kontor/backend/internal/fx"
	"github.com/reusing-code/kontor/backend/internal/httputil"
	"github.com/reusing-code/kontor/backend/internal/llm"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/storage"
	"github.com/reusing-code/kontor/backend/internal/storage/link"
)

const ModuleID = "ledger"

const reapplyMatchWordsTimeout = 30 * time.Second

type Handler struct {
	store         *Store
	logger        *slog.Logger
	ledgerImport  *ImportService
	ledgerEmail   *EmailService
	suggester     *CategorySuggester
	recurring     *RecurringService
	bank          *BankService
	encryptionKey []byte
	// enabled checks the module of a reference target; nil skips the check.
	enabled module.EnablementSource
	// now is the clock of the analyses; nil uses time.Now.
	now func() time.Time
}

// afterImport links the new internal transfers first, so the suggestions do
// not categorize them, and then starts the background runs that follow new
// transactions. A suggestion run applies the match words itself; without the
// LLM that is done here.
func (h *Handler) afterImport(userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), transferDetectTimeout)
	linked, err := h.store.AutoLinkLedgerTransfers(ctx, userID)
	cancel()
	if err != nil {
		h.logger.Warn("ledger transfer detection failed", "userId", userID, "error", err)
	} else if linked > 0 {
		h.logger.Info("ledger transfers linked", "userId", userID, "pairs", linked)
	}
	if h.suggester.Enabled() {
		h.suggester.RunInBackground(userID)
	} else {
		h.reapplyMatchWords(context.Background(), userID)
	}
	h.recurring.RunInBackground(userID)
}

// reapplyMatchWords runs after a category changed: the open transactions that
// its match words now catch get the category. The change itself is already
// stored, so a failure is only logged.
func (h *Handler) reapplyMatchWords(ctx context.Context, userID string) int {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reapplyMatchWordsTimeout)
	defer cancel()
	matched, err := h.store.ReapplyLedgerMatchWords(ctx, userID)
	if err != nil {
		h.logger.Warn("re-applying ledger match words failed", "userId", userID, "error", err)
	} else if matched > 0 {
		h.logger.Info("ledger match words re-applied", "userId", userID, "matched", matched)
	}
	return matched
}

type Module struct {
	store            *Store
	coreStore        *core.Store
	handler          *Handler
	logger           *slog.Logger
	emailScanEnabled bool
	scanInterval     time.Duration
	encryptionKey    []byte
	bank             BankConfig
}

// Config carries the ledger module's background scan settings.
type Config struct {
	EmailScanInterval time.Duration
	// EmailMaxExtractionFailures is how often the model may give no usable
	// answer for a message before it is ignored; zero uses the default.
	EmailMaxExtractionFailures int
	EncryptionKey              string
	// Extractor reads order data from emails and suggests categories; nil
	// behaves like llm.Disabled.
	Extractor llm.Extractor
	// Rates converts email order totals for matching against transactions in
	// another currency; nil behaves like fx.Disabled.
	Rates fx.Rates
	// Suggest sizes the LLM category suggestion runs; zero values use the
	// defaults.
	Suggest SuggestConfig
	// Drafts receives recurring payments proposed as contracts; nil disables
	// the detection.
	Drafts *drafts.Store
	// Classifier proposes the scanned messages worth an entry as drafts in
	// Drafts; nil (or no Drafts store) disables the entry side of the scan.
	Classifier *extraction.Classifier
	// Bank enables the Enable Banking import; a nil client disables it.
	Bank BankConfig
}

// BankConfig wires the Enable Banking client into the module.
type BankConfig struct {
	Client    *enablebanking.Client
	PublicURL string
	// SyncInterval between automatic syncs per account; 0 disables only the
	// automatic sync (expiry mails and state pruning keep running).
	SyncInterval time.Duration
	// Mailer sends the consent expiry reminders; nil or unconfigured SMTP skips them.
	Mailer BankMailer
}

func New(e *storage.Engine, links *link.Registry, coreStore *core.Store, cfg Config, logger *slog.Logger) *Module {
	store := NewStore(e, links)

	encryptionKey, err := cryptoutil.NormalizeEncryptionKey(cfg.EncryptionKey)
	if err != nil {
		logger.Warn("encryption key unavailable", "error", err)
	}

	extractor := cfg.Extractor
	if extractor == nil {
		extractor = llm.Disabled{}
	}

	emailService := NewEmailService(store, extractor, cfg.Rates, logger)
	emailService.SetMaxExtractionFailures(cfg.EmailMaxExtractionFailures)
	emailService.actions.setEncryptionKey(encryptionKey)

	handler := &Handler{
		store:         store,
		logger:        logger,
		ledgerImport:  NewImportService(store, logger),
		ledgerEmail:   emailService,
		suggester:     NewCategorySuggester(store, extractor, cfg.Suggest, logger),
		encryptionKey: encryptionKey,
		enabled:       coreStore,
	}
	if cfg.Bank.Client != nil {
		if len(encryptionKey) == 0 {
			logger.Warn("bank import disabled", "reason", "no valid encryption key")
		} else {
			handler.bank = NewBankService(BankServiceConfig{
				Client:        cfg.Bank.Client,
				Store:         store,
				Enabled:       enablement(coreStore),
				EncryptionKey: encryptionKey,
				PublicURL:     cfg.Bank.PublicURL,
				AfterImport:   handler.afterImport,
				Logger:        logger,
			})
		}
	}
	if cfg.Drafts != nil {
		handler.recurring = NewRecurringService(store, cfg.Drafts, coreStore, logger)
	}
	if cfg.Drafts != nil && cfg.Classifier != nil {
		emailService.SetEntrySide(cfg.Classifier, cfg.Drafts)
	}

	scanEnabled := true
	if cfg.EmailScanInterval <= 0 {
		logger.Info("ledger email scan scheduler disabled", "reason", "LEDGER_EMAIL_SCAN_INTERVAL is 0")
		scanEnabled = false
	} else if len(encryptionKey) == 0 {
		logger.Info("ledger email scan scheduler disabled", "reason", "no valid encryption key")
		scanEnabled = false
	}
	handler.ledgerEmail.autoResume = scanEnabled

	return &Module{
		store:            store,
		coreStore:        coreStore,
		handler:          handler,
		logger:           logger,
		emailScanEnabled: scanEnabled,
		scanInterval:     cfg.EmailScanInterval,
		encryptionKey:    encryptionKey,
		bank:             cfg.Bank,
	}
}

// enablement returns nil for a nil store, so the typed nil never reaches an interface.
func enablement(s *core.Store) module.EnablementSource {
	if s == nil {
		return nil
	}
	return s
}

// BankImportEnabled reports whether the Enable Banking import is usable.
func (m *Module) BankImportEnabled() bool { return m.handler.bank != nil }

// BankCallback is the public redirect target of the bank consent; the server
// mounts it outside the authenticated API.
func (m *Module) BankCallback(w http.ResponseWriter, r *http.Request) {
	m.handler.BankCallback(w, r)
}

func (m *Module) ID() string { return ModuleID }

func (m *Module) Store() *Store { return m.store }

func (m *Module) RegisterRoutes(r *module.Router) {
	h := m.handler
	r.Handle("POST /api/v1/ledger/imports/preview", h.LedgerImportPreview)
	r.Handle("POST /api/v1/ledger/imports/{previewId}/commit", h.LedgerImportCommit)
	r.Handle("GET /api/v1/ledger/categories", h.ListLedgerCategories)
	r.Handle("POST /api/v1/ledger/categories", h.CreateLedgerCategory)
	r.Handle("GET /api/v1/ledger/categories/{id}", h.GetLedgerCategory)
	r.Handle("PUT /api/v1/ledger/categories/{id}", h.UpdateLedgerCategory)
	r.Handle("DELETE /api/v1/ledger/categories/{id}", h.DeleteLedgerCategory)
	r.Handle("GET /api/v1/ledger/accounts", h.ListLedgerAccounts)
	r.Handle("POST /api/v1/ledger/accounts", h.CreateLedgerAccount)
	r.Handle("GET /api/v1/ledger/accounts/{accountId}", h.GetLedgerAccount)
	r.Handle("PUT /api/v1/ledger/accounts/{accountId}", h.UpdateLedgerAccount)
	r.Handle("DELETE /api/v1/ledger/accounts/{accountId}", h.DeleteLedgerAccount)
	r.Handle("GET /api/v1/ledger/accounts/{accountId}/delete-summary", h.GetLedgerAccountDeleteSummary)
	r.Handle("GET /api/v1/ledger/accounts/{accountId}/transactions", h.ListLedgerTransactions)
	r.Handle("POST /api/v1/ledger/accounts/{accountId}/balance", h.SetLedgerAccountBalance)
	r.Handle("DELETE /api/v1/ledger/accounts/{accountId}/balance/{asOf}", h.DeleteLedgerAccountBalance)
	r.Handle("GET /api/v1/ledger/email-accounts", h.ListLedgerEmailAccounts)
	r.Handle("POST /api/v1/ledger/email-accounts", h.CreateLedgerEmailAccount)
	r.Handle("POST /api/v1/ledger/email-accounts/folders", h.ListLedgerEmailFolders)
	r.Handle("GET /api/v1/ledger/email-accounts/{emailAccountId}", h.GetLedgerEmailAccount)
	r.Handle("PUT /api/v1/ledger/email-accounts/{emailAccountId}", h.UpdateLedgerEmailAccount)
	r.Handle("DELETE /api/v1/ledger/email-accounts/{emailAccountId}", h.DeleteLedgerEmailAccount)
	r.Handle("POST /api/v1/ledger/email-accounts/{emailAccountId}/test", h.TestLedgerEmailAccount)
	r.Handle("POST /api/v1/ledger/email-accounts/{emailAccountId}/scan", h.ScanLedgerEmailAccount)
	r.Handle("GET /api/v1/ledger/email-accounts/{emailAccountId}/scan", h.GetLedgerEmailScanStatus)
	r.Handle("POST /api/v1/ledger/email-accounts/{emailAccountId}/mailbox-actions/retry", h.RetryLedgerEmailMailboxActions)
	r.Handle("GET /api/v1/ledger/email-orders", h.ListLedgerEmailOrders)
	r.Handle("GET /api/v1/ledger/email-orders/{emailOrderId}", h.GetLedgerEmailOrder)
	r.Handle("GET /api/v1/ledger/email-orders/{emailOrderId}/candidates", h.ListLedgerEmailOrderCandidates)
	r.Handle("POST /api/v1/ledger/email-orders/{emailOrderId}/link", h.LinkLedgerEmailOrder)
	r.Handle("POST /api/v1/ledger/email-orders/{emailOrderId}/reject", h.RejectLedgerEmailOrder)
	r.Handle("GET /api/v1/ledger/email-links/{entityType}/{entityId}", h.ListLedgerEmailLinks)
	r.Handle("GET /api/v1/ledger/imports", h.ListLedgerImports)
	r.Handle("GET /api/v1/ledger/imports/{importId}/delete-summary", h.GetLedgerImportDeleteSummary)
	r.Handle("DELETE /api/v1/ledger/imports/{importId}", h.UndoLedgerImport)
	r.Handle("GET /api/v1/ledger/review-queue", h.ListLedgerTransactionsReviewQueue)
	r.Handle("GET /api/v1/ledger/transactions", h.ListAllLedgerTransactions)
	r.Handle("GET /api/v1/ledger/transactions/{transactionId}", h.GetLedgerTransaction)
	r.Handle("PUT /api/v1/ledger/transactions/{transactionId}", h.UpdateLedgerTransactionDetails)
	r.Handle("DELETE /api/v1/ledger/transactions/{transactionId}", h.DeleteLedgerTransaction)
	r.Handle("POST /api/v1/ledger/transactions/{transactionId}/references", h.AddLedgerTransactionReference)
	r.Handle("DELETE /api/v1/ledger/transactions/{transactionId}/references/{type}/{targetId}", h.RemoveLedgerTransactionReference)
	r.Handle("PUT /api/v1/ledger/transactions/{transactionId}/splits", h.SetLedgerTransactionSplits)
	r.Handle("GET /api/v1/ledger/transactions/{transactionId}/transfer-candidates", h.ListLedgerTransferCandidates)
	r.Handle("POST /api/v1/ledger/transactions/{transactionId}/transfer-link", h.LinkLedgerTransfer)
	r.Handle("DELETE /api/v1/ledger/transactions/{transactionId}/transfer-link", h.UnlinkLedgerTransfer)
	r.Handle("POST /api/v1/ledger/transactions/{transactionId}/review", h.ReviewLedgerTransaction)
	r.Handle("POST /api/v1/ledger/transactions/review-batch", h.ReviewLedgerTransactionsBatch)
	r.Handle("POST /api/v1/ledger/category-suggestions/run", h.RunLedgerCategorySuggestions)
	r.Handle("GET /api/v1/ledger/category-suggestions/status", h.GetLedgerCategorySuggestionStatus)
	r.Handle("POST /api/v1/ledger/recurring/run", h.RunLedgerRecurringDetection)
	r.Handle("GET /api/v1/ledger/analysis/spending", h.GetLedgerSpendingAnalysis)
	r.Handle("GET /api/v1/ledger/analysis/cash-flow", h.GetLedgerCashFlowAnalysis)
	r.Handle("GET /api/v1/ledger/analysis/ranking", h.GetLedgerRankingAnalysis)
	r.Handle("GET /api/v1/ledger/analysis/net-worth", h.GetLedgerNetWorthAnalysis)
	r.Handle("GET /api/v1/ledger/analysis/category-breakdown", h.GetLedgerCategoryBreakdownAnalysis)
	r.Handle("GET /api/v1/ledger/bank/aspsps", h.ListBankASPSPs)
	r.Handle("GET /api/v1/ledger/bank/connections", h.ListBankConnections)
	r.Handle("POST /api/v1/ledger/bank/connections/authorize", h.AuthorizeBank)
	r.Handle("DELETE /api/v1/ledger/bank/connections/{id}", h.DisconnectBank)
	r.Handle("PUT /api/v1/ledger/bank/connections/{id}/accounts/{uid}", h.MapBankAccount)
	r.Handle("DELETE /api/v1/ledger/bank/connections/{id}/accounts/{uid}", h.UnmapBankAccount)
	r.Handle("POST /api/v1/ledger/bank/connections/{id}/sync", h.SyncBankConnection)
}

// EmailDraftHooks returns the decision hooks of the email draft source.
func (m *Module) EmailDraftHooks() drafts.SourceHooks {
	return EmailDraftHooks{store: m.store, logger: m.logger, actions: m.handler.ledgerEmail.actions}
}

// DraftHooks returns the decision hooks of the ledger draft source
// (recurring payments proposed as contracts).
func (m *Module) DraftHooks() drafts.SourceHooks {
	return RecurringDraftHooks{store: m.store, enabled: m.coreStore, logger: m.logger}
}

func (m *Module) Seed(ctx context.Context, userID string) error {
	return m.handler.SeedLedgerDefaults(ctx, userID)
}

func (m *Module) StartBackground(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() { m.handler.ledgerImport.cache.RunCleanup(ctx) })
	m.handler.suggester.SetBackground(ctx, wg)
	m.handler.recurring.SetBackground(ctx, wg)
	m.handler.ledgerEmail.SetBackground(ctx, wg)
	m.startBankScheduler(ctx, wg)
	if !m.emailScanEnabled {
		return
	}
	sched := NewEmailScanScheduler(m.store, m.coreStore, m.handler.ledgerEmail, m.encryptionKey, m.scanInterval, m.logger)
	sched.Start(ctx, wg)
}

// storeError maps ledger store errors, including module-specific sentinels,
// to HTTP responses.
func (h *Handler) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		httputil.Error(h.logger, w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrTargetModuleDisabled):
		writeModuleDisabled(w, err)
	case errors.Is(err, storage.ErrConflict), errors.Is(err, ErrLedgerFileImported), errors.Is(err, ErrLedgerTransferLinked):
		httputil.Error(h.logger, w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrLedgerCategoryHasChild), errors.Is(err, ErrLedgerCategoryHasCycle), errors.Is(err, ErrLedgerTransferInvalid), errors.Is(err, ErrLedgerSplitInvalid):
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrLedgerLinksInvalid), errors.Is(err, ErrLedgerScanSinceInvalid), errors.Is(err, ErrLedgerTransactionIDsEmpty):
		httputil.Error(h.logger, w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrLedgerPreviewExpired):
		httputil.Error(h.logger, w, http.StatusGone, err.Error())
	default:
		h.logger.Error("store error", "error", err)
		httputil.Error(h.logger, w, http.StatusInternalServerError, "internal error")
	}
}

func (m *Module) Prefix(userID string) []byte {
	return module.Prefix(userID, ModuleID)
}

func (m *Module) startBankScheduler(ctx context.Context, wg *sync.WaitGroup) {
	if m.handler.bank == nil || m.coreStore == nil {
		return
	}
	if m.bank.SyncInterval <= 0 {
		m.logger.Info("automatic bank sync disabled", "reason", "ENABLE_BANKING_SYNC_INTERVAL is 0")
	}
	NewBankSyncScheduler(m.bankSchedulerConfig()).Start(ctx, wg)
}

func (m *Module) bankSchedulerConfig() BankSyncSchedulerConfig {
	return BankSyncSchedulerConfig{
		Service:   m.handler.bank,
		Store:     m.store,
		Users:     m.coreStore,
		Mailer:    m.bank.Mailer,
		PublicURL: m.bank.PublicURL,
		Interval:  m.bank.SyncInterval,
		Logger:    m.logger,
	}
}

// LocateEntity implements module.EntityLocator for ledger transactions.
func (m *Module) LocateEntity(ctx context.Context, userID, entityType string, id uuid.UUID) (string, bool, error) {
	if entityType != "transaction" {
		return "", false, nil
	}
	if _, err := m.store.GetLedgerTransaction(ctx, userID, id); err != nil {
		return "", true, err
	}
	return "/ledger/transactions/" + id.String(), true, nil
}
