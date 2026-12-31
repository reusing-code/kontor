package link

import (
	"context"
	"slices"
	"strings"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

// Dependent is implemented by stores with records about single entities of
// any module (paperless document links, source emails) that are of no use once
// the entity is gone.
type Dependent interface {
	// DeleteEntity removes the records about one entity.
	DeleteEntity(txn *badger.Txn, userID, refType string, id uuid.UUID) error
	// Entities lists the entities with records, whether they exist or not.
	Entities(txn *badger.Txn, userID string) []Entity
}

// Entity names an item of a module or, as RefTransaction, a ledger transaction.
type Entity struct {
	Type string
	ID   uuid.UUID
}

func (r *Registry) AddDependent(d Dependent) {
	r.dependents = append(r.dependents, d)
}

// EntityDeleted removes what the dependents keep about a deleted entity,
// inside the transaction that deletes it.
func (r *Registry) EntityDeleted(txn *badger.Txn, userID, refType string, id uuid.UUID) error {
	for _, d := range r.dependents {
		if err := d.DeleteEntity(txn, userID, refType, id); err != nil {
			return err
		}
	}
	return nil
}

// EntityMissing reports whether the entity is known not to exist; false for a
// type no module is registered for.
func (r *Registry) EntityMissing(txn *badger.Txn, userID string, entity Entity) (bool, error) {
	if entity.Type == RefTransaction {
		if r.txnSide == nil {
			return false, nil
		}
		exists, err := r.txnSide.TransactionExists(txn, userID, entity.ID)
		return err == nil && !exists, err
	}
	target, ok := r.targets[entity.Type]
	if !ok {
		return false, nil
	}
	exists, err := target.Exists(txn, userID, entity.ID)
	return err == nil && !exists, err
}

// orphanChunk is how many entities one badger transaction checks.
const orphanChunk = 200

// DeleteOrphans removes the records of a user's entities that do not exist
// and returns the number of those entities. An interrupted run can be
// repeated.
func (r *Registry) DeleteOrphans(ctx context.Context, e *storage.Engine, userID string) (int, error) {
	deleted := 0
	for _, d := range r.dependents {
		var entities []Entity
		if err := e.View(func(txn *badger.Txn) error {
			entities = d.Entities(txn, userID)
			return nil
		}); err != nil {
			return deleted, err
		}
		for chunk := range slices.Chunk(entities, orphanChunk) {
			missing := 0
			if err := storage.RetryConflicts(ctx, orphanRetries, func() error {
				missing = 0
				return e.Update(func(txn *badger.Txn) error {
					for _, entity := range chunk {
						gone, err := r.EntityMissing(txn, userID, entity)
						if err != nil {
							return err
						}
						if !gone {
							continue
						}
						if err := d.DeleteEntity(txn, userID, entity.Type, entity.ID); err != nil {
							return err
						}
						missing++
					}
					return nil
				})
			}); err != nil {
				return deleted, err
			}
			deleted += missing
		}
	}
	return deleted, nil
}

const orphanRetries = 10

// EntitiesUnder reads the entities from the keys below prefix, which go on with
// {type}/{id}/. Keys with an ID that is no UUID are left out.
func EntitiesUnder(txn *badger.Txn, prefix []byte) []Entity {
	opts := badger.DefaultIteratorOptions
	opts.Prefix = prefix
	opts.PrefetchValues = false
	it := txn.NewIterator(opts)
	defer it.Close()
	var entities []Entity
	for it.Rewind(); it.Valid(); it.Next() {
		refType, rest, ok := strings.Cut(string(it.Item().Key()[len(prefix):]), "/")
		if !ok {
			continue
		}
		rawID, _, _ := strings.Cut(rest, "/")
		id, err := uuid.Parse(rawID)
		if err != nil {
			continue
		}
		entity := Entity{Type: refType, ID: id}
		// the keys of one entity are neighbours
		if len(entities) == 0 || entities[len(entities)-1] != entity {
			entities = append(entities, entity)
		}
	}
	return entities
}
