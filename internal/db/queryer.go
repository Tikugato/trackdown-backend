package db

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func CurrentSongCount(ctx context.Context, q Queryer, sourceKind string) (int, error) {
	return countFor(ctx, q, `
		SELECT count(*)
		FROM song_source ss
		JOIN source s ON s.id = ss.source_id
		WHERE s.kind = $1 AND ss.is_current`, sourceKind)
}

func DifficultyCount(ctx context.Context, q Queryer, sourceKind string) (int, error) {
	return countFor(ctx, q, `
		SELECT count(*)
		FROM song_difficulty sd
		JOIN source s ON s.id = sd.source_id
		WHERE s.kind = $1`, sourceKind)
}

func countFor(ctx context.Context, q Queryer, query string, sourceKind string) (int, error) {
	var count int
	if err := q.QueryRow(ctx, query, sourceKind).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
