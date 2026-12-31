package ledger

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/reusing-code/kontor/backend/internal/storage"

	"github.com/google/uuid"
)

// importInputError is an import failure caused by the request or the file
// (unknown source, unreadable CSV, invalid account choice); the handlers
// answer it with 400 and its message.
type importInputError struct{ err error }

func (e importInputError) Error() string { return e.err.Error() }
func (e importInputError) Unwrap() error { return e.err }

func invalidImport(err error) error { return importInputError{err} }

type ImportService struct {
	store  *Store
	cache  *PreviewCache
	logger *slog.Logger
}

func NewImportService(s *Store, logger *slog.Logger) *ImportService {
	return &ImportService{
		store:  s,
		cache:  NewPreviewCache(DefaultPreviewTTL),
		logger: logger,
	}
}

type PreviewRequest struct {
	File       io.Reader
	Filename   string
	SourceType SourceType
	AccountID  string // optional — required for comdirect, auto-resolved for DKB
	UserID     string
}

func (svc *ImportService) Preview(ctx context.Context, req PreviewRequest) (*PreviewResult, error) {
	provider, err := GetProvider(req.SourceType)
	if err != nil {
		return nil, invalidImport(err)
	}

	// Read all data so we can hash and parse
	data, err := io.ReadAll(req.File)
	if err != nil {
		return nil, invalidImport(fmt.Errorf("reading file: %w", err))
	}

	fileHash := fmt.Sprintf("%x", sha256.Sum256(data))

	if err := svc.store.CheckLedgerFileNew(ctx, req.UserID, fileHash); err != nil {
		return nil, err
	}

	// Parse
	parsed, err := provider.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, invalidImport(fmt.Errorf("parsing CSV: %w", err))
	}

	// Resolve account
	accountID := req.AccountID
	if accountID == "" && parsed.IBAN != "" {
		acc, err := svc.store.FindLedgerAccountByIBAN(ctx, req.UserID, parsed.IBAN)
		if err == nil {
			accountID = acc.ID.String()
		} else if !isNotFound(err) {
			return nil, fmt.Errorf("looking up IBAN: %w", err)
		}
	}

	// Fingerprint and dedup
	var txns []PreviewTransaction
	newCount := 0
	dupCount := 0
	categories, err := svc.store.ListLedgerCategories(ctx, req.UserID)
	if err != nil {
		return nil, fmt.Errorf("listing ledger categories: %w", err)
	}

	fingerprints := ImportFingerprints(accountID, parsed.Rows)
	for i, row := range parsed.Rows {
		fp := fingerprints[i]
		match := MatchFields(categories, row.CounterpartyName, row.Purpose)

		isDup := false
		if accountID != "" {
			exists, err := svc.store.LedgerTransactionFingerprintExists(ctx, req.UserID, fp)
			if err != nil {
				return nil, fmt.Errorf("checking fingerprint: %w", err)
			}
			isDup = exists
		}

		if isDup {
			dupCount++
		} else {
			newCount++
		}

		txns = append(txns, PreviewTransaction{
			Row:                  row,
			Fingerprint:          fp,
			IsDuplicate:          isDup,
			ReviewStatus:         LedgerTransactionReviewNeedsReview,
			CategorizationSource: LedgerCategorizationNone,
		})
		if match.Category != nil {
			txns[len(txns)-1].SuggestedCategoryID = match.Category.ID.String()
			txns[len(txns)-1].SuggestedCategoryName = match.Category.Name
			txns[len(txns)-1].CategorizationSource = LedgerCategorizationKeyword
		}
	}

	previewID := uuid.New().String()
	result := &PreviewResult{
		PreviewID:     previewID,
		SourceType:    req.SourceType,
		Filename:      req.Filename,
		FileSHA256:    fileHash,
		AccountID:     accountID,
		IBAN:          parsed.IBAN,
		BankName:      parsed.BankName,
		Transactions:  txns,
		TotalRows:     len(txns),
		NewRows:       newCount,
		DuplicateRows: dupCount,
		Warnings:      parsed.Warnings,
		Balance:       parsed.Balance,
	}

	svc.cache.Put(previewID, result)

	svc.logger.Info("import preview created",
		"previewId", previewID,
		"sourceType", req.SourceType,
		"total", len(txns),
		"new", newCount,
		"duplicates", dupCount,
	)

	return result, nil
}

type CommitRequest struct {
	PreviewID  string
	AccountID  string              // can override or provide for first-time comdirect
	NewAccount *LedgerAccountInput // create new account if needed
	UserID     string
}

type CommitResult struct {
	BatchID       uuid.UUID `json:"batchId"`
	AccountID     uuid.UUID `json:"accountId"`
	ImportedRows  int       `json:"importedRows"`
	DuplicateRows int       `json:"duplicateRows"`
}

// ErrLedgerImportRunning means another commit of the same preview has not finished.
var ErrLedgerImportRunning = errors.New("this import is still running")

// Commit stores the rows of a preview. After an interruption the same call
// continues where it stopped, for as long as the preview is cached.
func (svc *ImportService) Commit(ctx context.Context, req CommitRequest) (*CommitResult, error) {
	entry, err := svc.cache.get(req.PreviewID)
	if err != nil {
		return nil, err
	}
	if !entry.commit.TryLock() {
		return nil, ErrLedgerImportRunning
	}
	defer entry.commit.Unlock()
	preview := entry.result

	accountID, err := svc.commitAccount(ctx, req, entry)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	batch, err := svc.commitBatch(ctx, req.UserID, accountID, entry, now)
	if err != nil {
		return nil, err
	}

	// Build transactions; the store skips duplicates
	var txns []LedgerTransaction
	categories, err := svc.store.ListLedgerCategories(ctx, req.UserID)
	if err != nil {
		return nil, fmt.Errorf("listing ledger categories: %w", err)
	}
	rows := make([]ParsedRow, len(preview.Transactions))
	for i, pt := range preview.Transactions {
		rows[i] = pt.Row
	}
	fingerprints := ImportFingerprints(accountID.String(), rows)
	for i, row := range rows {
		txns = append(txns, newLedgerTransactionFromRow(row, accountID, batch.ID, preview.SourceType, fingerprints[i], categories, now))
	}

	var balance *LedgerBalanceSnapshot
	if preview.Balance != nil {
		// the undo finds the snapshot of a batch by its source and time
		balance = &LedgerBalanceSnapshot{
			AccountID: accountID, AsOf: preview.Balance.AsOf, AmountMinor: preview.Balance.AmountMinor,
			Source: batch.SourceType, RecordedAt: batch.CreatedAt,
		}
	}

	commitResult, err := svc.store.CommitLedgerImportWithBalance(ctx, req.UserID, batch, txns, balance)
	if err != nil {
		return nil, err
	}

	svc.cache.Delete(req.PreviewID)

	svc.logger.Info("import committed",
		"batchId", batch.ID,
		"accountId", accountID,
		"imported", commitResult.ImportedRows,
		"duplicates", commitResult.DuplicateRows,
	)

	return &CommitResult{
		BatchID:       batch.ID,
		AccountID:     accountID,
		ImportedRows:  commitResult.ImportedRows,
		DuplicateRows: commitResult.DuplicateRows,
	}, nil
}

// commitAccount returns the account to import into, creating the requested new
// one unless an earlier commit of the preview already did.
func (svc *ImportService) commitAccount(ctx context.Context, req CommitRequest, entry *cacheEntry) (uuid.UUID, error) {
	if raw := cmp.Or(req.AccountID, entry.result.AccountID); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return uuid.Nil, invalidImport(fmt.Errorf("invalid accountId: %w", err))
		}
		if _, err := svc.store.GetLedgerAccount(ctx, req.UserID, id); err != nil {
			return uuid.Nil, fmt.Errorf("account not found: %w", err)
		}
		return id, nil
	}
	if req.NewAccount == nil {
		return uuid.Nil, invalidImport(errors.New("no account specified and no new account provided"))
	}
	if err := req.NewAccount.Validate(); err != nil {
		return uuid.Nil, invalidImport(fmt.Errorf("invalid new account: %w", err))
	}
	if id := entry.commit.newAccountID; id != uuid.Nil {
		_, err := svc.store.GetLedgerAccount(ctx, req.UserID, id)
		if err == nil || !isNotFound(err) {
			return id, err
		}
	}
	now := time.Now().UTC()
	account := LedgerAccount{
		ID:        uuid.New(),
		Name:      req.NewAccount.Name,
		Bank:      req.NewAccount.Bank,
		IBAN:      req.NewAccount.IBAN,
		Currency:  req.NewAccount.Currency,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := svc.store.CreateLedgerAccount(ctx, req.UserID, account); err != nil {
		return uuid.Nil, err
	}
	entry.commit.newAccountID = account.ID
	return account.ID, nil
}

// commitBatch returns the batch an earlier commit of the preview started, or a
// new one.
func (svc *ImportService) commitBatch(ctx context.Context, userID string, accountID uuid.UUID, entry *cacheEntry, now time.Time) (LedgerImportBatch, error) {
	if started := entry.commit.batch; started.ID != uuid.Nil {
		_, err := svc.store.GetLedgerImport(ctx, userID, started.ID)
		switch {
		case err == nil && started.AccountID != accountID:
			return LedgerImportBatch{}, invalidImport(errors.New("this import was started for another account"))
		case err == nil:
			started.UpdatedAt = now
			return started, nil
		case !isNotFound(err):
			return LedgerImportBatch{}, err
		}
	}
	entry.commit.batch = LedgerImportBatch{
		ID:            uuid.New(),
		AccountID:     accountID,
		SourceType:    string(entry.result.SourceType),
		ParserVersion: ParserVersion,
		Filename:      entry.result.Filename,
		FileSHA256:    entry.result.FileSHA256,
		Status:        ImportStatusCommitted,
		TotalRows:     entry.result.TotalRows,
		Warnings:      entry.result.Warnings,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	return entry.commit.batch, nil
}

// newLedgerTransactionFromRow builds a needs-review transaction from a parsed
// row, applying the keyword categories.
func newLedgerTransactionFromRow(row ParsedRow, accountID, batchID uuid.UUID, source SourceType, fingerprint string, categories []LedgerCategory, now time.Time) LedgerTransaction {
	match := MatchFields(categories, row.CounterpartyName, row.Purpose)
	var categoryID *uuid.UUID
	categorizationSource := LedgerCategorizationNone
	if match.Category != nil {
		id := match.Category.ID
		categoryID = &id
		categorizationSource = LedgerCategorizationKeyword
	}
	return LedgerTransaction{
		ID:                   uuid.New(),
		AccountID:            accountID,
		CategoryID:           categoryID,
		BookingDate:          row.BookingDate,
		ValueDate:            row.ValueDate,
		AmountMinor:          row.AmountMinor,
		Currency:             row.Currency,
		CounterpartyName:     row.CounterpartyName,
		CounterpartyIBAN:     row.CounterpartyIBAN,
		Purpose:              row.Purpose,
		BankReference:        row.BankReference,
		ReviewStatus:         LedgerTransactionReviewNeedsReview,
		CategorizationSource: categorizationSource,
		SourceType:           string(source),
		ImportBatchID:        batchID,
		Fingerprint:          fingerprint,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
}

func isNotFound(err error) bool {
	return errors.Is(err, storage.ErrNotFound)
}
