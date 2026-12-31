package storage

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/dgraph-io/badger/v4"
)

// Snapshot holds the records under a key prefix as they were at one moment.
type Snapshot struct {
	e      *Engine
	keys   [][]byte
	values map[string][]byte
}

// Snapshot reads the records under prefix except those skip accepts (nil:
// none).
func (e *Engine) Snapshot(prefix []byte, skip func(key []byte) bool) (*Snapshot, error) {
	s := &Snapshot{e: e, values: map[string][]byte{}}
	err := e.View(func(txn *badger.Txn) error {
		return IteratePrefix(txn, prefix, func(key, val []byte) error {
			if skip != nil && skip(key) {
				return nil
			}
			s.keys = append(s.keys, bytes.Clone(key))
			s.values[string(key)] = bytes.Clone(val)
			return nil
		})
	})
	return s, err
}

func (s *Snapshot) Has(key []byte) bool {
	_, ok := s.values[string(key)]
	return ok
}

// restoreChunk is how many records one transaction of Restore checks.
const restoreChunk = 200

// Restore writes back the records that changed or are gone; keys that were
// added since stay. It takes several transactions and can be repeated.
func (s *Snapshot) Restore(ctx context.Context) error {
	for chunk := range slices.Chunk(s.keys, restoreChunk) {
		if err := RetryConflicts(ctx, restoreAttempts, func() error {
			return s.e.Update(func(txn *badger.Txn) error {
				for _, key := range chunk {
					same, err := hasValue(txn, key, s.values[string(key)])
					if err != nil {
						return err
					}
					if same {
						continue
					}
					if err := txn.Set(key, s.values[string(key)]); err != nil {
						return err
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

const restoreAttempts = 10

func hasValue(txn *badger.Txn, key, want []byte) (bool, error) {
	item, err := txn.Get(key)
	if errors.Is(err, badger.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	same := false
	err = item.Value(func(val []byte) error {
		same = bytes.Equal(val, want)
		return nil
	})
	return same, err
}
