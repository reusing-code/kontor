package categories

import (
	"errors"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
)

func TestNameIndex(t *testing.T) {
	insurance := Category{ID: uuid.New(), Name: "Insurance", NameKey: "categoryNames.insurance"}
	telecom := Category{ID: uuid.New(), Name: "Telecommunications", NameKey: "categoryNames.telecommunications"}
	hardware := Category{ID: uuid.New(), Name: "PC Hardware", NameKey: "categoryNames.pcHardware"}
	own := Category{ID: uuid.New(), Name: "Versicherung"}
	index := NameIndex([]Category{insurance, telecom, hardware})

	for name, want := range map[string]uuid.UUID{
		"insurance":          insurance.ID,
		"versicherung":       insurance.ID,
		"versicherungen":     insurance.ID,
		"telecommunications": telecom.ID,
		"telekommunikation":  telecom.ID,
		"pc hardware":        hardware.ID,
		"pchardware":         hardware.ID,
		"pc-hardware":        hardware.ID,
	} {
		if got, ok := index[name]; !ok || got != want {
			t.Errorf("index[%q] = %s, %v; want %s", name, got, ok, want)
		}
	}
	if _, ok := index["kitchen"]; ok {
		t.Error("index has a category that does not exist")
	}

	// A category's own name wins over another one's translation, whatever
	// the order.
	for _, cats := range [][]Category{{insurance, own}, {own, insurance}} {
		if got := NameIndex(cats)["versicherung"]; got != own.ID {
			t.Errorf("versicherung = %s, want the category named so", got)
		}
	}
}

func TestImportLookup_CreatesMissingCategoryOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	insurance := Category{ID: uuid.New(), Name: "Insurance", NameKey: "categoryNames.insurance"}
	if err := s.Create(ctx, testUserID, storeTestModule, insurance); err != nil {
		t.Fatal(err)
	}
	lookup, err := s.NewImportLookup(ctx, testUserID, storeTestModule)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	if id, err := lookup.Resolve(ctx, "VERSICHERUNG", now); err != nil || id != insurance.ID {
		t.Errorf("Resolve(VERSICHERUNG) = %s, %v", id, err)
	}
	first, err := lookup.Resolve(ctx, "Streaming", now)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := lookup.Resolve(ctx, "streaming", now); err != nil || again != first {
		t.Errorf("second Resolve = %s, %v; want %s", again, err, first)
	}
	cats, _ := s.List(ctx, testUserID, storeTestModule)
	if len(cats) != 2 {
		t.Fatalf("categories = %+v", cats)
	}
	if created, _ := s.Get(ctx, testUserID, storeTestModule, first); created.Name != "Streaming" {
		t.Errorf("created = %+v", created)
	}
}

func TestExists(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	cat := makeCategory("Insurance")
	if err := s.Create(ctx, testUserID, storeTestModule, cat); err != nil {
		t.Fatal(err)
	}
	check := func(module string, id uuid.UUID) error {
		return s.e.View(func(txn *badger.Txn) error { return Exists(testUserID, module, id)(txn) })
	}
	if err := check(storeTestModule, cat.ID); err != nil {
		t.Errorf("existing = %v", err)
	}
	if err := check(storeTestModule, uuid.New()); !errors.Is(err, ErrUnknownCategory) {
		t.Errorf("unknown = %v", err)
	}
	if err := check("purchases", cat.ID); !errors.Is(err, ErrUnknownCategory) {
		t.Errorf("other module = %v", err)
	}
}

func TestMoveInputValidate(t *testing.T) {
	if err := (&MoveInput{}).Validate(); err == nil {
		t.Error("empty categoryId accepted")
	}
	if err := (&MoveInput{CategoryID: uuid.New()}).Validate(); err != nil {
		t.Error(err)
	}
}
