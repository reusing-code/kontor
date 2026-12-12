package drafts

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	// retentionFirstRun is the delay before the first pass, so it does not
	// compete with the startup work.
	retentionFirstRun = time.Minute
	retentionInterval = 24 * time.Hour
)

// Retention deletes decided drafts older than maxAge for every user, once
// shortly after start and then daily. Every source dedupes without the
// decided draft, so a pruned draft is not proposed again (see backend
// AGENTS.md, Drafts).
type Retention struct {
	store    *Store
	userIDs  func(ctx context.Context) ([]string, error)
	maxAge   time.Duration
	logger   *slog.Logger
	now      func() time.Time
	firstRun time.Duration
	interval time.Duration
}

// NewRetention builds the retention loop; maxAge 0 disables it. userIDs
// lists every user (wired in internal/server, drafts does not import core).
func NewRetention(store *Store, userIDs func(ctx context.Context) ([]string, error), maxAge time.Duration, logger *slog.Logger) *Retention {
	return &Retention{
		store:    store,
		userIDs:  userIDs,
		maxAge:   maxAge,
		logger:   logger.With("component", "drafts-retention"),
		now:      time.Now,
		firstRun: retentionFirstRun,
		interval: retentionInterval,
	}
}

// Start runs the loop on wg until ctx ends.
func (r *Retention) Start(ctx context.Context, wg *sync.WaitGroup) {
	if r.maxAge <= 0 {
		r.logger.Info("drafts retention disabled", "reason", "DRAFTS_RETENTION is 0")
		return
	}
	r.logger.Info("drafts retention started", "retention", r.maxAge)
	wg.Go(func() {
		timer := time.NewTimer(r.firstRun)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				r.logger.Info("drafts retention stopped")
				return
			case <-timer.C:
				r.RunAll(ctx)
				timer.Reset(r.interval)
			}
		}
	})
}

// RunAll prunes the decided drafts of every user and returns how many it
// deleted. A failing user is logged and skipped.
func (r *Retention) RunAll(ctx context.Context) int {
	userIDs, err := r.userIDs(ctx)
	if err != nil {
		r.logger.Error("listing users for the drafts retention", "error", err)
		return 0
	}
	cutoff := r.now().Add(-r.maxAge)
	total := 0
	for _, userID := range userIDs {
		if ctx.Err() != nil {
			break
		}
		n, err := r.store.PruneDecided(ctx, userID, cutoff)
		total += n
		if err != nil && ctx.Err() == nil {
			r.logger.Error("pruning decided drafts", "userId", userID, "error", err)
		}
	}
	if total > 0 {
		r.logger.Info("decided drafts pruned", "drafts", total, "users", len(userIDs))
	}
	return total
}
