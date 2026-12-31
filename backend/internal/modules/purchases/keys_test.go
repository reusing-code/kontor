package purchases

import (
	"testing"

	"github.com/dgraph-io/badger/v4"
)

// TestStoreKeys_Pinned guards the DB key schema of AGENTS.md.
func TestStoreKeys_Pinned(t *testing.T) {
	s, cats := newStoreEnv(t)
	category := makeCategory("Computers")
	mustCreateCategory(t, cats, category)
	p := makePurchase(category.ID, "Laptop")
	mustCreatePurchase(t, s, p)
	for _, key := range []string{
		"u/" + testUserID + "/mod/purchases/pur/" + p.ID.String(),
		"u/" + testUserID + "/mod/purchases/idx/cat_pur/" + p.CategoryID.String() + "/" + p.ID.String(),
	} {
		if err := s.e.View(func(txn *badger.Txn) error {
			_, err := txn.Get([]byte(key))
			return err
		}); err != nil {
			t.Errorf("key %q: %v", key, err)
		}
	}
}
