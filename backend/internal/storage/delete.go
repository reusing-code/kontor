package storage

import (
	"context"
	"slices"

	"github.com/dgraph-io/badger/v4"
)

// deleteChunk is how many keys one badger transaction deletes.
const deleteChunk = 500

// DeletePrefix deletes the keys under prefix that keep refuses (nil: all of
// them) and returns their number. It takes several transactions, so an
// interrupted run leaves a part; running it again goes on.
func (e *Engine) DeletePrefix(ctx context.Context, prefix []byte, keep func(key []byte) bool) (int, error) {
	var keys [][]byte
	if err := e.View(func(txn *badger.Txn) error {
		it := txn.NewIterator(badger.IteratorOptions{Prefix: prefix})
		defer it.Close()
		for it.Rewind(); it.Valid(); it.Next() {
			if key := it.Item().Key(); keep == nil || !keep(key) {
				keys = append(keys, slices.Clone(key))
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for chunk := range slices.Chunk(keys, deleteChunk) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := e.Update(func(txn *badger.Txn) error {
			for _, key := range chunk {
				if err := txn.Delete(key); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}
