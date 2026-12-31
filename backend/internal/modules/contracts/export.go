package contracts

import (
	"context"
	"encoding/json"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/categories"
	"github.com/reusing-code/kontor/backend/internal/module"
)

const sectionSchemaVersion = 0

type exportSection struct {
	SchemaVersion uint64                `json:"schemaVersion"`
	Categories    []categories.Category `json:"categories"`
	Contracts     []Contract            `json:"contracts"`
}

func (m *Module) IsEmpty(ctx context.Context, userID string) (bool, error) {
	items, err := m.store.List(ctx, userID)
	if err != nil {
		return false, err
	}
	return len(items) == 0, nil
}

func (m *Module) ExportSection(_ context.Context, userID string) (json.RawMessage, error) {
	section := exportSection{SchemaVersion: sectionSchemaVersion}
	// one read transaction, so no contract refers to a category the section lacks
	if err := m.store.e.View(func(txn *badger.Txn) error {
		var err error
		if section.Categories, err = categories.ListTxn(txn, userID, ModuleID); err != nil {
			return err
		}
		section.Contracts, err = m.store.ListTxn(txn, userID)
		return err
	}); err != nil {
		return nil, err
	}
	return json.Marshal(section)
}

func (m *Module) PrepareImport(data json.RawMessage, res *module.ImportResult) (module.ImportFunc, error) {
	var section exportSection
	if err := json.Unmarshal(data, &section); err != nil {
		return nil, module.InvalidSectionf("invalid contracts section: %v", err)
	}
	if section.SchemaVersion != sectionSchemaVersion {
		return nil, module.InvalidSectionf("contracts section has schema version %d, this version supports %d", section.SchemaVersion, sectionSchemaVersion)
	}
	known, err := module.UniqueIDs("contract category", section.Categories, func(c categories.Category) uuid.UUID { return c.ID })
	if err != nil {
		return nil, err
	}
	if _, err := module.UniqueIDs("contract", section.Contracts, func(c Contract) uuid.UUID { return c.ID }); err != nil {
		return nil, err
	}
	for _, contract := range section.Contracts {
		if known[contract.CategoryID] {
			continue
		}
		// a category deleted while an item import or a create was filling it
		restored := categories.NewRestored(contract.CategoryID, contract.CreatedAt)
		known[restored.ID] = true
		section.Categories = append(section.Categories, restored)
		res.Warnf("contracts: category %s is not in the file; its contracts are in the new category %q", restored.ID, restored.Name)
	}

	return func(ctx context.Context, userID string, res *module.ImportResult) error {
		if err := m.categories.Replace(ctx, userID, ModuleID, section.Categories); err != nil {
			return err
		}
		res.Add(ModuleID+"Categories", len(section.Categories))
		for _, contract := range section.Contracts {
			if err := m.store.Create(ctx, userID, contract); err != nil {
				return err
			}
		}
		res.Add("contracts", len(section.Contracts))
		return nil
	}, nil
}

func (m *Module) PruneDeadLinks(ctx context.Context, userID string, res *module.ImportResult) error {
	pruned, err := m.store.PruneDeadTransactionLinks(ctx, userID)
	if err != nil {
		return err
	}
	if pruned > 0 {
		res.Warnf("contracts: removed %d link(s) to missing ledger transactions", pruned)
	}
	return nil
}

func (m *Module) DeleteData(ctx context.Context, userID string) error {
	return m.deleteData(ctx, userID, nil)
}

func (m *Module) Checkpoint(userID string) (module.RollbackFunc, error) {
	return module.NewCheckpoint(m.store.e, m.Prefix(userID), nil, func(ctx context.Context, keep func([]byte) bool) error {
		return m.deleteData(ctx, userID, keep)
	})
}

func (m *Module) deleteData(ctx context.Context, userID string, keep func(key []byte) bool) error {
	return module.DeleteAll(ctx, m.store.e, m.Prefix(userID), keep, func() error {
		return m.store.DeleteAll(ctx, userID, keep)
	})
}
