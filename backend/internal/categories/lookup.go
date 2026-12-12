package categories

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
)

// ErrUnknownCategory is the move check's error for a category that does not
// exist in the module.
var ErrUnknownCategory = errors.New("unknown category")

// translations maps a nameKey to known translations of the seeded name (all
// lowercase), so an import finds the category under a translated name.
var translations = map[string][]string{
	"categoryNames.insurance":          {"versicherung", "versicherungen"},
	"categoryNames.banking":            {"banking / portfolios", "bankwesen", "finanzen"},
	"categoryNames.telecommunications": {"telekommunikation"},
	"categoryNames.pcHardware":         {"pc-hardware"},
	"categoryNames.entertainment":      {"unterhaltung"},
	"categoryNames.kitchen":            {"küche"},
	"categoryNames.tools":              {"werkzeuge", "werkzeug"},
	"categoryNames.household":          {"haushalt"},
}

// NameIndex maps the lower-case names an import may use for a category to
// its ID: the name, the nameKey suffix (e.g. "insurance") and the known
// translations. A name wins over a suffix or translation of another
// category.
func NameIndex(cats []Category) map[string]uuid.UUID {
	byName := make(map[string]uuid.UUID, len(cats))
	addIfMissing := func(name string, id uuid.UUID) {
		if _, exists := byName[name]; !exists {
			byName[name] = id
		}
	}
	for _, c := range cats {
		byName[strings.ToLower(c.Name)] = c.ID
		if c.NameKey == "" {
			continue
		}
		if suffix, ok := strings.CutPrefix(c.NameKey, "categoryNames."); ok {
			addIfMissing(strings.ToLower(suffix), c.ID)
		}
		for _, t := range translations[c.NameKey] {
			addIfMissing(t, c.ID)
		}
	}
	return byName
}

// ImportLookup resolves the category names of one import for a module and
// creates a missing category once.
type ImportLookup struct {
	store  *Store
	userID string
	module string
	byName map[string]uuid.UUID
}

// NewImportLookup loads the module's categories for an import.
func (s *Store) NewImportLookup(ctx context.Context, userID, module string) (*ImportLookup, error) {
	cats, err := s.List(ctx, userID, module)
	if err != nil {
		return nil, err
	}
	return &ImportLookup{store: s, userID: userID, module: module, byName: NameIndex(cats)}, nil
}

// Resolve returns the ID of the category called name (see NameIndex,
// case-insensitive) and creates it with exactly that name when there is
// none.
func (l *ImportLookup) Resolve(ctx context.Context, name string, now time.Time) (uuid.UUID, error) {
	key := strings.ToLower(name)
	if id, ok := l.byName[key]; ok {
		return id, nil
	}
	cat := New(uuid.New(), CategoryInput{Name: name}, now)
	if err := l.store.Create(ctx, l.userID, l.module, cat); err != nil {
		return uuid.Nil, fmt.Errorf("failed to create category: %w", err)
	}
	l.byName[key] = cat.ID
	return cat.ID, nil
}

// MoveInput is the body of a move to another category.
type MoveInput struct {
	CategoryID uuid.UUID `json:"categoryId"`
}

// Validate checks the input.
func (m *MoveInput) Validate() error {
	if m.CategoryID == uuid.Nil {
		return errors.New("categoryId is required")
	}
	return nil
}

// Exists returns the check of a move into category id of module: it reads
// the category inside the move's transaction, so a concurrent delete
// conflicts, and fails with ErrUnknownCategory when there is none.
func Exists(userID, module string, id uuid.UUID) func(*badger.Txn) error {
	return func(txn *badger.Txn) error {
		_, err := txn.Get(Key(userID, module, id))
		if errors.Is(err, badger.ErrKeyNotFound) {
			return ErrUnknownCategory
		}
		return err
	}
}
