package catalogue

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
)

type Schedule struct {
	Incremental time.Duration
	Reconcile   time.Duration
}

type Syncers []*Syncer

func NewSyncers(pool *pgxpool.Pool, sources []RankedSource, log *slog.Logger) Syncers {
	syncers := make(Syncers, 0, len(sources))
	for _, source := range sources {
		syncers = append(syncers, NewSyncer(pool, source, log))
	}
	return syncers
}

func (all Syncers) Ready() bool {
	for _, s := range all {
		if s.ready.Load() {
			return true
		}
	}
	return false
}

func (all Syncers) CheckCatalogue(ctx context.Context) bool {
	present := false
	for _, s := range all {
		present = s.CheckCatalogue(ctx) || present
	}
	return present
}

func (all Syncers) Run(ctx context.Context, schedule Schedule) {
	for _, s := range all {
		s.bootstrap(ctx)
	}

	incremental := time.NewTicker(schedule.Incremental)
	defer incremental.Stop()
	reconcile := time.NewTicker(schedule.Reconcile)
	defer reconcile.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-incremental.C:
			for _, s := range all {
				s.runOnce(ctx, "incremental", s.Incremental)
			}
		case <-reconcile.C:
			for _, s := range all {
				s.runOnce(ctx, "reconcile", s.Reconcile)
			}
		}
	}
}

func (s *Syncer) CheckCatalogue(ctx context.Context) bool {
	count, err := db.CurrentSongCount(ctx, s.pool, s.source.Kind())
	if err != nil {
		s.log.ErrorContext(ctx, "catalogue check failed", "error", err)
		return false
	}
	if count == 0 {
		return false
	}
	s.ready.Store(true)
	s.log.InfoContext(ctx, "catalogue present", "songs", count)
	return true
}

func (s *Syncer) bootstrap(ctx context.Context) {
	if s.CheckCatalogue(ctx) && s.snapshotPresent(ctx) {
		return
	}
	s.runOnce(ctx, "first build", s.Reconcile)
}

func (s *Syncer) snapshotPresent(ctx context.Context) bool {
	count, err := db.DifficultyCount(ctx, s.pool, s.source.Kind())
	if err != nil {
		s.log.ErrorContext(ctx, "difficulty snapshot check failed", "error", err)
		return true
	}
	return count > 0
}

func (s *Syncer) runOnce(ctx context.Context, name string, run func(context.Context) (Result, error)) {
	started := time.Now()
	s.log.InfoContext(ctx, "catalogue sync started", "sync", name)
	result, err := run(ctx)
	if err != nil {
		s.log.ErrorContext(ctx, "catalogue sync failed", "sync", name, "error", err)
		return
	}
	if result.PoolSize > 0 {
		s.ready.Store(true)
	}
	s.log.InfoContext(ctx, "catalogue synced",
		"sync", name,
		"scanned", result.Scanned,
		"stored", result.Stored,
		"skipped", result.Skipped,
		"delisted", result.Delisted,
		"pruned", result.Pruned,
		"pool_size", result.PoolSize,
		"took", time.Since(started).Round(time.Millisecond).String())
}
