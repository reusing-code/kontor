package ledger

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/kontor/backend/internal/storage"
)

const DefaultPreviewTTL = 15 * time.Minute

type PreviewCache struct {
	mu      sync.Mutex
	entries map[string]*cacheEntry
	ttl     time.Duration
}

type cacheEntry struct {
	result    *PreviewResult
	expiresAt time.Time
	commit    previewCommit
}

// previewCommit remembers what an interrupted commit of the preview has
// stored, so the next one continues with it. The lock is held while a commit
// runs.
type previewCommit struct {
	sync.Mutex
	newAccountID uuid.UUID
	batch        LedgerImportBatch
}

func NewPreviewCache(ttl time.Duration) *PreviewCache {
	if ttl <= 0 {
		ttl = DefaultPreviewTTL
	}
	return &PreviewCache{
		entries: make(map[string]*cacheEntry),
		ttl:     ttl,
	}
}

func (c *PreviewCache) Put(id string, result *PreviewResult) {
	c.mu.Lock()
	defer c.mu.Unlock()

	exp := time.Now().Add(c.ttl)
	result.ExpiresAt = exp
	c.entries[id] = &cacheEntry{result: result, expiresAt: exp}
}

func (c *PreviewCache) get(id string) (*cacheEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.entries[id]
	if !ok {
		return nil, storage.ErrNotFound
	}
	if time.Now().After(entry.expiresAt) {
		delete(c.entries, id)
		return nil, ErrLedgerPreviewExpired
	}
	return entry, nil
}

func (c *PreviewCache) Delete(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

// Cleanup drops the expired previews.
func (c *PreviewCache) Cleanup() {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	for id, entry := range c.entries {
		if now.After(entry.expiresAt) {
			delete(c.entries, id)
		}
	}
}

// RunCleanup calls Cleanup once per TTL until ctx ends, so abandoned
// previews do not stay in memory until the next restart.
func (c *PreviewCache) RunCleanup(ctx context.Context) {
	ticker := time.NewTicker(c.ttl)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.Cleanup()
		}
	}
}
