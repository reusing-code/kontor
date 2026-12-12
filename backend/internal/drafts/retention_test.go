package drafts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dgraph-io/badger/v4"
	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

var pruneCutoff = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

// putDrafts writes drafts as they are, with their timestamps; pending ones
// also get their source key, like Store.Create.
func putDrafts(t *testing.T, store *Store, userID string, drafts ...Draft) {
	t.Helper()
	for start := 0; start < len(drafts); start += 200 {
		err := store.e.Update(func(txn *badger.Txn) error {
			for _, d := range drafts[start:min(start+200, len(drafts))] {
				if d.Status == StatusPending {
					if err := txn.Set(sourceKey(userID, d.Source.Kind, d.Source.Ref), []byte(d.ID.String())); err != nil {
						return err
					}
				}
				if err := storage.SetJSON(txn, itemKey(userID, d.ID), d); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("writing drafts: %v", err)
		}
	}
}

// draftAt is a draft with the given status, last changed at updated and,
// unless decided is zero, decided then.
func draftAt(ref, status string, updated, decided time.Time) Draft {
	d := Draft{
		ID:         uuid.New(),
		Status:     status,
		TargetType: TargetPurchase,
		Input:      json.RawMessage(`{"itemName":"Drill"}`),
		Source:     Source{Kind: SourcePaperless, Ref: ref},
		CreatedAt:  updated.Add(-time.Hour),
		UpdatedAt:  updated,
	}
	if !decided.IsZero() {
		d.DecidedAt = &decided
	}
	return d
}

func openStore(t *testing.T) *Store {
	t.Helper()
	e, err := storage.Open(t.TempDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("opening engine: %v", err)
	}
	t.Cleanup(func() { e.Close() })
	return NewStore(e)
}

func exists(t *testing.T, store *Store, userID string, id uuid.UUID) bool {
	t.Helper()
	_, err := store.Get(context.Background(), userID, id)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("Get: %v", err)
	}
	return err == nil
}

func TestStore_PruneDecided(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	old, recent := pruneCutoff.Add(-time.Hour), pruneCutoff.Add(time.Hour)

	oldAccepted := draftAt("1", StatusAccepted, old, old)
	oldRejected := draftAt("2", StatusRejected, old, old)
	// without decidedAt the last change counts
	oldNoDecidedAt := draftAt("3", StatusAccepted, old, time.Time{})
	recentAccepted := draftAt("4", StatusAccepted, recent, recent)
	recentRejected := draftAt("5", StatusRejected, recent, recent)
	// decided before the cutoff, but changed later: decidedAt wins
	decidedBeforeUpdatedAfter := draftAt("6", StatusRejected, recent, old)
	oldPending := draftAt("7", StatusPending, old, time.Time{})
	// the source of a pruned draft has a new pending draft
	newPendingSameSource := draftAt("1", StatusPending, recent, time.Time{})
	putDrafts(t, store, testUserID, oldAccepted, oldRejected, oldNoDecidedAt, recentAccepted, recentRejected,
		decidedBeforeUpdatedAfter, oldPending, newPendingSameSource)
	otherUser := "00000000-0000-0000-0000-000000000002"
	foreign := draftAt("1", StatusAccepted, old, old)
	putDrafts(t, store, otherUser, foreign)

	n, err := store.PruneDecided(ctx, testUserID, pruneCutoff)
	if err != nil || n != 4 {
		t.Fatalf("PruneDecided = %d, %v; want 4", n, err)
	}
	for _, d := range []Draft{oldAccepted, oldRejected, oldNoDecidedAt, decidedBeforeUpdatedAfter} {
		if exists(t, store, testUserID, d.ID) {
			t.Errorf("draft %s (ref %s) was kept", d.Status, d.Source.Ref)
		}
	}
	for _, d := range []Draft{recentAccepted, recentRejected, oldPending, newPendingSameSource} {
		if !exists(t, store, testUserID, d.ID) {
			t.Errorf("draft %s (ref %s) was pruned", d.Status, d.Source.Ref)
		}
	}
	if !exists(t, store, otherUser, foreign.ID) {
		t.Error("another user's draft was pruned")
	}

	for _, ref := range []string{"1", "7"} {
		if has, err := store.HasSource(ctx, testUserID, SourcePaperless, ref); err != nil || !has {
			t.Errorf("source %s: HasSource = %v, %v; want the pending draft's key", ref, has, err)
		}
	}
	var srcTarget string
	if err := store.e.View(func(txn *badger.Txn) error {
		item, err := txn.Get(sourceKey(testUserID, SourcePaperless, "1"))
		if err != nil {
			return err
		}
		v, err := item.ValueCopy(nil)
		srcTarget = string(v)
		return err
	}); err != nil || srcTarget != newPendingSameSource.ID.String() {
		t.Errorf("source key = %q, %v; want %s", srcTarget, err, newPendingSameSource.ID)
	}

	pending, total, err := store.Counts(ctx, testUserID)
	if err != nil || pending != 2 || total != 4 {
		t.Errorf("Counts = %d pending, %d total, %v; want 2 and 4", pending, total, err)
	}
	listed, err := store.List(ctx, testUserID, "")
	if err != nil || len(listed) != 4 {
		t.Errorf("List = %d drafts, %v; want 4", len(listed), err)
	}

	if n, err := store.PruneDecided(ctx, testUserID, pruneCutoff); err != nil || n != 0 {
		t.Errorf("second PruneDecided = %d, %v; want 0", n, err)
	}
}

func TestStore_PruneDecidedManyInOneRun(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	old := pruneCutoff.Add(-24 * time.Hour)
	const count = 2*pruneChunk + 37
	drafts := make([]Draft, 0, count+1)
	for i := range count {
		status := StatusAccepted
		if i%2 == 1 {
			status = StatusRejected
		}
		drafts = append(drafts, draftAt(fmt.Sprint(i), status, old, old))
	}
	kept := draftAt("pending", StatusPending, old, time.Time{})
	putDrafts(t, store, testUserID, append(drafts, kept)...)

	n, err := store.PruneDecided(ctx, testUserID, pruneCutoff)
	if err != nil || n != count {
		t.Fatalf("PruneDecided = %d, %v; want %d", n, err, count)
	}
	pending, total, err := store.Counts(ctx, testUserID)
	if err != nil || pending != 1 || total != 1 {
		t.Errorf("Counts = %d pending, %d total, %v; want 1 and 1", pending, total, err)
	}
}

func TestStore_PruneDecidedStopsWithContext(t *testing.T) {
	store := openStore(t)
	old := pruneCutoff.Add(-time.Hour)
	putDrafts(t, store, testUserID, draftAt("1", StatusAccepted, old, old))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := store.PruneDecided(ctx, testUserID, pruneCutoff); err == nil || n != 0 {
		t.Errorf("PruneDecided = %d, %v; want 0 and the context error", n, err)
	}
}

// A draft decided through the store is pruned once it is older than the
// cutoff, and accept-batch then reports it as not found without creating.
func TestAcceptBatch_PrunedDraftIsNotFound(t *testing.T) {
	env := setupBatch(t)
	accepted := env.valid(t, "1")
	rejected := env.valid(t, "2")
	if res := env.accept(t, accepted.ID); res[0].Status != BatchAccepted {
		t.Fatalf("accept = %+v", res[0])
	}
	if rec := do(t, env.mux, "POST", "/api/v1/drafts/"+rejected.ID.String()+"/reject", nil); rec.Code != 200 {
		t.Fatalf("reject = %d", rec.Code)
	}
	if n, err := env.store.PruneDecided(context.Background(), testUserID, time.Now().Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("PruneDecided = %d, %v; want 2", n, err)
	}

	res := env.accept(t, accepted.ID, rejected.ID)
	for i, r := range res {
		if r.Status != BatchFailed || r.Code != CodeNotFound {
			t.Errorf("result %d = %+v, want not_found", i, r)
		}
	}
	if len(env.creator.entities) != 1 || len(env.creator.calls) != 1 {
		t.Errorf("entities = %d, create calls = %d; want only the first accept", len(env.creator.entities), len(env.creator.calls))
	}
}

func TestRetention_RunAllPrunesEveryUser(t *testing.T) {
	store := openStore(t)
	now := pruneCutoff.Add(90 * 24 * time.Hour)
	users := []string{testUserID, "00000000-0000-0000-0000-000000000002"}
	var keep []Draft
	for _, u := range users {
		old := draftAt("old", StatusAccepted, pruneCutoff.Add(-time.Minute), pruneCutoff.Add(-time.Minute))
		fresh := draftAt("fresh", StatusRejected, pruneCutoff.Add(time.Minute), pruneCutoff.Add(time.Minute))
		putDrafts(t, store, u, old, fresh)
		keep = append(keep, fresh)
	}
	r := NewRetention(store, func(context.Context) ([]string, error) { return users, nil }, 90*24*time.Hour, slog.New(slog.DiscardHandler))
	r.now = func() time.Time { return now }

	if n := r.RunAll(context.Background()); n != 2 {
		t.Fatalf("RunAll = %d, want 2", n)
	}
	for i, u := range users {
		if _, total, _ := store.Counts(context.Background(), u); total != 1 || !exists(t, store, u, keep[i].ID) {
			t.Errorf("user %s: total = %d, want only the recent draft", u, total)
		}
	}
}

func waitGroupDone(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func TestRetention_RunsAtStartAndStopsWithContext(t *testing.T) {
	store := openStore(t)
	old := time.Now().Add(-48 * time.Hour)
	putDrafts(t, store, testUserID, draftAt("1", StatusAccepted, old, old))
	var listed atomic.Int32
	r := NewRetention(store, func(context.Context) ([]string, error) {
		listed.Add(1)
		return []string{testUserID}, nil
	}, 24*time.Hour, slog.New(slog.DiscardHandler))
	r.firstRun = 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	r.Start(ctx, &wg)
	deadline := time.Now().Add(5 * time.Second)
	for listed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if waitGroupDone(&wg, 20*time.Millisecond) {
		t.Fatal("the loop ended before its context")
	}
	cancel()
	if !waitGroupDone(&wg, 5*time.Second) {
		t.Fatal("the loop did not stop with its context")
	}
	if listed.Load() != 1 {
		t.Errorf("runs = %d, want 1 at start", listed.Load())
	}
	if _, total, _ := store.Counts(context.Background(), testUserID); total != 0 {
		t.Errorf("total = %d, want the old draft pruned", total)
	}
}

func TestRetention_ZeroDisables(t *testing.T) {
	store := openStore(t)
	r := NewRetention(store, func(context.Context) ([]string, error) {
		t.Error("a disabled retention listed users")
		return nil, nil
	}, 0, slog.New(slog.DiscardHandler))
	r.firstRun = 0
	var wg sync.WaitGroup
	r.Start(context.Background(), &wg)
	if !waitGroupDone(&wg, time.Second) {
		t.Fatal("a disabled retention started a goroutine")
	}
}
