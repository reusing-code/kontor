package auto

import (
	"context"
	"encoding/json"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/module"
)

const sectionSchemaVersion = 0

type exportSection struct {
	SchemaVersion uint64      `json:"schemaVersion"`
	Vehicles      []Vehicle   `json:"vehicles"`
	CostEntries   []CostEntry `json:"costEntries"`
}

func (m *Module) IsEmpty(ctx context.Context, userID string) (bool, error) {
	vehicles, err := m.store.ListVehicles(ctx, userID)
	if err != nil {
		return false, err
	}
	return len(vehicles) == 0, nil
}

func (m *Module) ExportSection(_ context.Context, userID string) (json.RawMessage, error) {
	section := exportSection{SchemaVersion: sectionSchemaVersion, CostEntries: []CostEntry{}}
	if err := m.store.e.View(func(txn *badger.Txn) error {
		var err error
		if section.Vehicles, err = m.store.vehicles.ListTxn(txn, userID); err != nil {
			return err
		}
		for _, vehicle := range section.Vehicles {
			entries, err := m.store.costs.ListByParentTxn(txn, userID, vehicle.ID)
			if err != nil {
				return err
			}
			section.CostEntries = append(section.CostEntries, entries...)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return json.Marshal(section)
}

func (m *Module) PrepareImport(data json.RawMessage, _ *module.ImportResult) (module.ImportFunc, error) {
	var section exportSection
	if err := json.Unmarshal(data, &section); err != nil {
		return nil, module.InvalidSectionf("invalid auto section: %v", err)
	}
	if section.SchemaVersion != sectionSchemaVersion {
		return nil, module.InvalidSectionf("auto section has schema version %d, this version supports %d", section.SchemaVersion, sectionSchemaVersion)
	}
	known, err := module.UniqueIDs("vehicle", section.Vehicles, func(v Vehicle) uuid.UUID { return v.ID })
	if err != nil {
		return nil, err
	}
	if _, err := module.UniqueIDs("cost entry", section.CostEntries, func(c CostEntry) uuid.UUID { return c.ID }); err != nil {
		return nil, err
	}
	for _, entry := range section.CostEntries {
		if !known[entry.VehicleID] {
			return nil, module.InvalidSectionf("cost entry %s belongs to vehicle %s, which is not in the file", entry.ID, entry.VehicleID)
		}
	}

	return func(ctx context.Context, userID string, res *module.ImportResult) error {
		for _, vehicle := range section.Vehicles {
			if err := m.store.CreateVehicle(ctx, userID, vehicle); err != nil {
				return err
			}
		}
		res.Add("vehicles", len(section.Vehicles))
		for _, entry := range section.CostEntries {
			if err := m.store.CreateCostEntry(ctx, userID, entry); err != nil {
				return err
			}
		}
		res.Add("costEntries", len(section.CostEntries))
		return nil
	}, nil
}

func (m *Module) PruneDeadLinks(ctx context.Context, userID string, res *module.ImportResult) error {
	pruned, err := m.store.PruneDeadTransactionLinks(ctx, userID)
	if err != nil {
		return err
	}
	if pruned > 0 {
		res.Warnf("auto: removed %d link(s) to missing ledger transactions", pruned)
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
		if err := m.store.costs.DeleteAll(ctx, userID, keep); err != nil {
			return err
		}
		return m.store.vehicles.DeleteAll(ctx, userID, keep)
	})
}
