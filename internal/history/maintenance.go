package history

import (
	"context"
	"log/slog"
	"time"

	"github.com/tikugato/trackdown-backend/internal/db"
)

const (
	monthsAhead    = 2
	guestRetention = 30
	guestAlias     = "Guest"
)

var partitioned = []string{"message", "lobby_event"}

type Maintenance struct {
	pool      db.Queryer
	retention time.Duration
	log       *slog.Logger
}

func NewMaintenance(pool db.Queryer, retention time.Duration, log *slog.Logger) *Maintenance {
	return &Maintenance{pool: pool, retention: retention, log: log}
}

func (m *Maintenance) Run(ctx context.Context, every time.Duration) {
	m.Once(ctx)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.Once(ctx)
		}
	}
}

func (m *Maintenance) Once(ctx context.Context) {
	if err := m.EnsurePartitions(ctx); err != nil {
		m.log.ErrorContext(ctx, "partition maintenance failed", "error", err)
	}
	removed, err := m.TrimMessages(ctx)
	if err != nil {
		m.log.ErrorContext(ctx, "message retention failed", "error", err)
	}
	scrubbed, err := m.ScrubGuests(ctx)
	if err != nil {
		m.log.ErrorContext(ctx, "guest scrub failed", "error", err)
	}
	expired, err := m.ExpireSessions(ctx)
	if err != nil {
		m.log.ErrorContext(ctx, "session expiry failed", "error", err)
	}
	m.log.InfoContext(ctx, "nightly maintenance done",
		"messages_removed", removed, "guests_scrubbed", scrubbed, "sessions_expired", expired)
}

func (m *Maintenance) ExpireSessions(ctx context.Context) (int64, error) {
	tag, err := m.pool.Exec(ctx, `DELETE FROM player_session WHERE expires_at < now()`)
	if err != nil {
		return 0, fail("expire player sessions", err)
	}
	return tag.RowsAffected(), nil
}

func (m *Maintenance) EnsurePartitions(ctx context.Context) error {
	for _, table := range partitioned {
		_, err := m.pool.Exec(ctx, `
			SELECT ensure_month_partition($1, (now() + (offsets || ' month')::interval)::date)
			FROM generate_series(0, $2) AS offsets`, table, monthsAhead)
		if err != nil {
			return fail("ensure partitions for "+table, err)
		}
	}
	return nil
}

func (m *Maintenance) TrimMessages(ctx context.Context) (int64, error) {
	tag, err := m.pool.Exec(ctx, `DELETE FROM message WHERE sent_at < now() - $1::interval`, m.retention)
	if err != nil {
		return 0, fail("trim messages", err)
	}
	return tag.RowsAffected(), nil
}

func (m *Maintenance) ScrubGuests(ctx context.Context) (int64, error) {
	tag, err := m.pool.Exec(ctx, `
		UPDATE player SET display_name = $1
		WHERE is_guest AND display_name <> $1
		  AND last_seen_at < now() - make_interval(days => $2)`, guestAlias, guestRetention)
	if err != nil {
		return 0, fail("scrub guest names", err)
	}
	return tag.RowsAffected(), nil
}
