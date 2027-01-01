package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/module"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

const sectionSchemaVersion = 0

type exportSection struct {
	SchemaVersion uint64                 `json:"schemaVersion"`
	Accounts      []LedgerAccount        `json:"accounts"`
	Categories    []LedgerCategory       `json:"categories"`
	Imports       []LedgerImportBatch    `json:"imports"`
	Transactions  []LedgerTransaction    `json:"transactions"`
	EmailAccounts []exportedEmailAccount `json:"emailAccounts"`
	EmailOrders   []LedgerEmailOrder     `json:"emailOrders"`
	// Balances is optional: exports from before balances existed have none.
	Balances []LedgerBalanceSnapshot `json:"balances,omitempty"`
}

func (m *Module) IsEmpty(ctx context.Context, userID string) (bool, error) {
	accounts, err := m.store.ListLedgerAccounts(ctx, userID)
	if err != nil {
		return false, err
	}
	imports, err := m.store.ListLedgerImports(ctx, userID)
	if err != nil {
		return false, err
	}
	emailAccounts, err := m.store.ListLedgerEmailAccounts(ctx, userID)
	if err != nil {
		return false, err
	}
	emailOrders, err := m.store.ListLedgerEmailOrders(ctx, userID)
	if err != nil {
		return false, err
	}
	return len(accounts) == 0 && len(imports) == 0 && len(emailAccounts) == 0 && len(emailOrders) == 0, nil
}

func (m *Module) ExportSection(_ context.Context, userID string) (json.RawMessage, error) {
	section := exportSection{SchemaVersion: sectionSchemaVersion}
	// one read transaction, so a sync or import running meanwhile cannot leave
	// transactions of an account or batch the section lacks
	if err := m.store.e.View(func(txn *badger.Txn) error {
		var err error
		if section.Accounts, err = collectLedgerAccounts(txn, userID); err != nil {
			return err
		}
		if section.Categories, err = collectLedgerCategories(txn, userID); err != nil {
			return err
		}
		if section.Imports, err = storage.List[LedgerImportBatch](txn, ledImpPrefix(userID)); err != nil {
			return err
		}
		if section.Transactions, err = collectLedgerTransactions(txn, userID); err != nil {
			return err
		}
		emailAccounts, err := storage.List[storedLedgerEmailAccount](txn, ledEmailAccPrefix(userID))
		if err != nil {
			return err
		}
		section.EmailAccounts = make([]exportedEmailAccount, 0, len(emailAccounts))
		for _, stored := range emailAccounts {
			section.EmailAccounts = append(section.EmailAccounts, exportedEmailAccount{LedgerEmailAccount: stored.account(), ScanAnchor: stored.ScanAnchor})
		}
		if section.EmailOrders, err = collectLedgerEmailOrders(txn, userID); err != nil {
			return err
		}
		section.Balances, err = collectLedgerBalanceSnapshots(txn, ledBalPrefix(userID))
		return err
	}); err != nil {
		return nil, err
	}
	return json.Marshal(section)
}

func (m *Module) PrepareImport(data json.RawMessage, res *module.ImportResult) (module.ImportFunc, error) {
	var section exportSection
	if err := json.Unmarshal(data, &section); err != nil {
		return nil, module.InvalidSectionf("invalid ledger section: %v", err)
	}
	if section.SchemaVersion != sectionSchemaVersion {
		return nil, module.InvalidSectionf("ledger section has schema version %d, this version supports %d", section.SchemaVersion, sectionSchemaVersion)
	}
	checked, err := checkImportedSection(section, res)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, userID string, res *module.ImportResult) error {
		return m.restoreSection(ctx, userID, checked, res)
	}, nil
}

// restoreSection writes a section checkImportedSection returned.
func (m *Module) restoreSection(ctx context.Context, userID string, section checkedSection, res *module.ImportResult) error {
	if err := m.replaceCategories(ctx, userID, section.Categories, res); err != nil {
		return err
	}
	for _, account := range section.Accounts {
		if err := m.store.CreateLedgerAccount(ctx, userID, account); err != nil {
			return err
		}
	}
	res.Add("ledgerAccounts", len(section.Accounts))
	for _, snapshot := range section.Balances {
		if err := m.store.PutLedgerBalanceSnapshot(ctx, userID, snapshot); err != nil {
			return err
		}
	}
	res.Add("ledgerBalances", len(section.Balances))

	if err := m.stripMissingReferences(userID, section.Transactions, res); err != nil {
		return err
	}
	if err := m.restoreTransactions(ctx, userID, section, res); err != nil {
		return err
	}
	if err := m.restoreBackLinks(ctx, userID, section.Transactions); err != nil {
		return err
	}

	for _, account := range section.emailAccounts {
		if err := m.store.CreateLedgerEmailAccount(ctx, userID, account); err != nil {
			return err
		}
	}
	res.Add("ledgerEmailAccounts", len(section.emailAccounts))
	for _, order := range section.EmailOrders {
		if err := m.store.CreateLedgerEmailOrder(ctx, userID, order); err != nil {
			return err
		}
	}
	res.Add("ledgerEmailOrders", len(section.EmailOrders))
	return nil
}

// stripMissingReferences removes references to items that do not exist (their
// module was not imported), so the transaction data stays consistent.
func (m *Module) stripMissingReferences(userID string, txns []LedgerTransaction, res *module.ImportResult) error {
	stripped := 0
	if err := m.store.e.View(func(txn *badger.Txn) error {
		for i := range txns {
			refs := txns[i].References
			kept := refs[:0:0]
			for _, ref := range refs {
				exists := false
				if target, err := m.store.links.Target(ref.Type); err == nil {
					if exists, err = target.Exists(txn, userID, ref.TargetID); err != nil {
						return err
					}
				}
				if !exists {
					stripped++
					continue
				}
				kept = append(kept, ref)
			}
			txns[i].References = kept
		}
		return nil
	}); err != nil {
		return err
	}
	if stripped > 0 {
		res.Warnf("ledger: removed %d reference(s) to items that were not imported", stripped)
	}
	return nil
}

// restoreBackLinks re-establishes the target side of the kept references, so
// linked items list their transactions again.
func (m *Module) restoreBackLinks(ctx context.Context, userID string, txns []LedgerTransaction) error {
	for chunk := range slices.Chunk(txns, ledgerCommitChunk) {
		if err := retryConflicts(ctx, func() error {
			return m.store.e.Update(func(txn *badger.Txn) error {
				for _, t := range chunk {
					for _, ref := range t.References {
						target, err := m.store.links.Target(ref.Type)
						if err != nil {
							continue
						}
						if err := target.AddLink(txn, userID, ref.TargetID, t.ID); err != nil {
							return err
						}
					}
				}
				return nil
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) PruneDeadLinks(context.Context, string, *module.ImportResult) error {
	// Transaction references are already filtered while the section is written.
	return nil
}

func (m *Module) replaceCategories(ctx context.Context, userID string, cats []LedgerCategory, res *module.ImportResult) error {
	existing, err := m.store.ListLedgerCategories(ctx, userID)
	if err != nil {
		return err
	}
	// children-first deletion: retry until the tree is gone
	for len(existing) > 0 {
		remaining := make([]LedgerCategory, 0, len(existing))
		for _, category := range existing {
			err := m.store.DeleteLedgerCategory(ctx, userID, category.ID)
			if errors.Is(err, ErrLedgerCategoryHasChild) {
				remaining = append(remaining, category)
				continue
			}
			if err != nil {
				return err
			}
		}
		if len(remaining) == len(existing) {
			return errors.New("could not delete existing ledger categories")
		}
		existing = remaining
	}

	// parents-first creation
	created := make(map[uuid.UUID]bool, len(cats))
	pending := cats
	for len(pending) > 0 {
		remaining := make([]LedgerCategory, 0, len(pending))
		for _, category := range pending {
			if category.ParentID != nil && !created[*category.ParentID] {
				remaining = append(remaining, category)
				continue
			}
			if err := m.store.CreateLedgerCategory(ctx, userID, category); err != nil {
				return err
			}
			created[category.ID] = true
			res.Add("ledgerCategories", 1)
		}
		if len(remaining) == len(pending) {
			return errors.New("ledger categories contain an unresolvable parent reference")
		}
		pending = remaining
	}
	return nil
}

func (m *Module) restoreTransactions(ctx context.Context, userID string, section checkedSection, res *module.ImportResult) error {
	byBatch := make(map[uuid.UUID][]LedgerTransaction)
	for _, txn := range section.Transactions {
		byBatch[txn.ImportBatchID] = append(byBatch[txn.ImportBatchID], txn)
	}
	duplicates := 0
	for _, batch := range section.Imports {
		commit, err := m.store.CommitLedgerImport(ctx, userID, batch, byBatch[batch.ID])
		if err != nil {
			return err
		}
		res.Add("ledgerImports", 1)
		res.Add("ledgerTransactions", commit.ImportedRows)
		duplicates += commit.DuplicateRows
		delete(byBatch, batch.ID)
	}
	// transactions whose batch is missing from the export get a synthetic batch
	for batchID, txns := range byBatch {
		if len(txns) == 0 {
			continue
		}
		synthetic := LedgerImportBatch{
			ID:         batchID,
			AccountID:  txns[0].AccountID,
			SourceType: "restore",
			Filename:   "restored-orphan-transactions",
			FileSHA256: fmt.Sprintf("restore-%s", batchID),
			Status:     "committed",
			TotalRows:  len(txns),
		}
		commit, err := m.store.CommitLedgerImport(ctx, userID, synthetic, txns)
		if err != nil {
			return err
		}
		res.Add("ledgerTransactions", commit.ImportedRows)
		duplicates += commit.DuplicateRows
		res.Warnf("%d transaction(s) referenced missing import batch %s", len(txns), batchID)
	}
	if duplicates > 0 {
		res.Warnf("ledger: skipped %d transaction(s) with the fingerprint of another one", duplicates)
	}
	return nil
}

// DeleteData is refused while a bank is connected: the connection holds the
// consent, which would stay open at the bank. Without the bank import nobody
// can disconnect, so then the connections stay, unmapped.
func (m *Module) DeleteData(ctx context.Context, userID string) error {
	if m.handler.bank.active() {
		connections, err := m.store.ListLedgerBankConnections(ctx, userID)
		if err != nil {
			return err
		}
		if len(connections) > 0 {
			return &module.BlockedError{Code: "bank_connected", Message: "disconnect the bank connections before deleting the ledger data"}
		}
	}
	return m.deleteData(ctx, userID, func(key []byte) bool { return isBankConnectionKey(userID, key) })
}

// Checkpoint leaves out the bank connections and pending consents: a sync or
// a consent can change them during the import, and an old session could not
// be used anymore. An account added since is unmapped when it is deleted.
func (m *Module) Checkpoint(userID string) (module.RollbackFunc, error) {
	exclude := func(key []byte) bool {
		return isBankConnectionKey(userID, key) || bytes.HasPrefix(key, ledBankStatePrefix(userID))
	}
	return module.NewCheckpoint(m.store.e, m.Prefix(userID), exclude, func(ctx context.Context, keep func([]byte) bool) error {
		return m.deleteData(ctx, userID, keep)
	})
}

func (m *Module) deleteData(ctx context.Context, userID string, keep func(key []byte) bool) error {
	return module.DeleteAll(ctx, m.store.e, m.Prefix(userID), keep, func() error {
		return m.store.deleteTransactionData(ctx, userID, keep)
	})
}
