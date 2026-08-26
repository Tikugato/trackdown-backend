package catalogue

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

type Result struct {
	Scanned  int
	Stored   int
	Skipped  int
	Delisted int64
	Pruned   int64
	PoolSize int
}

type Syncer struct {
	pool   *pgxpool.Pool
	source RankedSource
	log    *slog.Logger
	ready  atomic.Bool
}

func NewSyncer(pool *pgxpool.Pool, source RankedSource, log *slog.Logger) *Syncer {
	return &Syncer{pool: pool, source: source, log: log.With("source", source.Kind())}
}

func (s *Syncer) Source() RankedSource {
	return s.source
}

func (s *Syncer) Reconcile(ctx context.Context) (Result, error) {
	var total Result
	var seen []string
	err := s.source.EachRanked(ctx, false, func(page []RankedMap) (bool, error) {
		seen = append(seen, externalIDsOf(page)...)
		return true, s.persistInto(ctx, page, &total)
	})
	if err != nil {
		return Result{}, err
	}
	return total, s.delist(ctx, seen, &total)
}

func (s *Syncer) Incremental(ctx context.Context) (Result, error) {
	known, err := s.currentExternalIDs(ctx)
	if err != nil {
		return Result{}, err
	}
	var total Result
	err = s.source.EachRanked(ctx, true, func(page []RankedMap) (bool, error) {
		fresh := unknownOnly(page, known)
		if len(fresh) == 0 {
			return false, nil
		}
		return true, s.persistInto(ctx, fresh, &total)
	})
	if err != nil {
		return Result{}, err
	}
	return total, nil
}

func (s *Syncer) persistInto(ctx context.Context, page []RankedMap, total *Result) error {
	result, err := s.persist(ctx, page)
	if err != nil {
		return err
	}
	total.Scanned += result.Scanned
	total.Stored += result.Stored
	total.Skipped += result.Skipped
	total.PoolSize = result.PoolSize
	return nil
}

func (s *Syncer) currentExternalIDs(ctx context.Context) (map[string]struct{}, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	sourceID, err := db.SourceIDByKind(ctx, tx, s.source.Kind())
	if err != nil {
		return nil, err
	}
	return db.KnownExternalIDs(ctx, tx, sourceID)
}

func unknownOnly(page []RankedMap, known map[string]struct{}) []RankedMap {
	var fresh []RankedMap
	for _, m := range page {
		if _, seen := known[m.ExternalID]; !seen {
			fresh = append(fresh, m)
		}
	}
	return fresh
}

func (s *Syncer) persist(ctx context.Context, found []RankedMap) (Result, error) {
	complete, err := s.source.Complete(ctx, uniqueByHash(found))
	if err != nil {
		return Result{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	sourceID, poolID, err := openTarget(ctx, tx, s.source)
	if err != nil {
		return Result{}, err
	}
	rows, err := buildRows(ctx, tx, complete)
	if err != nil {
		return Result{}, err
	}
	if err := writeRows(ctx, tx, sourceID, poolID, rows); err != nil {
		return Result{}, err
	}
	result := Result{Scanned: len(found), Stored: len(rows), Skipped: len(found) - len(rows)}
	if result.PoolSize, err = db.RefreshPoolCount(ctx, tx, poolID); err != nil {
		return Result{}, err
	}
	return result, tx.Commit(ctx)
}

func (s *Syncer) delist(ctx context.Context, seen []string, total *Result) error {
	if len(seen) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	sourceID, poolID, err := openTarget(ctx, tx, s.source)
	if err != nil {
		return err
	}
	if err := finish(ctx, tx, sourceID, poolID, seen, total); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func openTarget(ctx context.Context, tx pgx.Tx, source RankedSource) (string, string, error) {
	sourceID, err := db.SourceIDByKind(ctx, tx, source.Kind())
	if err != nil {
		return "", "", err
	}
	spec := source.Pool()
	poolID, err := db.EnsurePool(ctx, tx, spec.Slug, spec.Name, spec.Blurb, rankedKind, sourceID)
	if err != nil {
		return "", "", err
	}
	return sourceID, poolID, nil
}

type preparedSong struct {
	row          db.SongRow
	aliases      []matching.Alias
	coverURL     string
	difficulties []Difficulty
}

func buildRows(ctx context.Context, tx pgx.Tx, found []RankedMap) ([]preparedSong, error) {
	artistIDs, err := db.UpsertNames(ctx, tx, db.ArtistTable, namesOf(found, func(m RankedMap) string { return m.Artist }))
	if err != nil {
		return nil, err
	}
	mapperIDs, err := db.UpsertNames(ctx, tx, db.MapperTable, namesOf(found, func(m RankedMap) string { return m.Mapper }))
	if err != nil {
		return nil, err
	}
	var rows []preparedSong
	for _, m := range found {
		if row, ok := songRow(m, artistIDs, mapperIDs); ok {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func songRow(m RankedMap, artistIDs, mapperIDs map[string]string) (preparedSong, bool) {
	if m.Duration <= 0 || m.Title == "" {
		return preparedSong{}, false
	}
	subtitle := distinctSubtitle(m.Title, m.Subtitle)
	row := db.SongRow{
		AudioHash:   strings.ToLower(m.Hash),
		Title:       m.Title,
		Subtitle:    db.Optional(subtitle),
		ArtistID:    lookup(artistIDs, m.Artist),
		MapperID:    lookup(mapperIDs, m.Mapper),
		BeatSaverID: db.Optional(m.BeatSaverID),
		BPM:         positive(m.BPM),
		DurationMS:  int(m.Duration / time.Millisecond),
		ExternalID:  m.ExternalID,
		RankedAt:    m.RankedAt(),
	}
	return preparedSong{row: row, coverURL: m.CoverURL, difficulties: m.Difficulties, aliases: matching.Aliases(matching.Song{
		Title:    m.Title,
		Subtitle: subtitle,
		Artist:   m.Artist,
		Manual:   m.AlsoKnownAs,
	})}, true
}

func distinctSubtitle(title, subtitle string) string {
	if subtitle == "" || strings.Contains(matching.Normalize(title), matching.Normalize(subtitle)) {
		return ""
	}
	return subtitle
}

func writeRows(ctx context.Context, tx pgx.Tx, sourceID, poolID string, prepared []preparedSong) error {
	if len(prepared) == 0 {
		return nil
	}
	rows := make([]db.SongRow, 0, len(prepared))
	for _, p := range prepared {
		rows = append(rows, p.row)
	}
	songIDs, err := db.UpsertSongs(ctx, tx, rows)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(prepared))
	externals := make([]string, 0, len(prepared))
	rankedAt := make([]*time.Time, 0, len(prepared))
	for _, p := range prepared {
		id, ok := songIDs[p.row.AudioHash]
		if !ok {
			continue
		}
		ids = append(ids, id)
		externals = append(externals, p.row.ExternalID)
		rankedAt = append(rankedAt, p.row.RankedAt)
	}
	if err := db.UpsertSongSources(ctx, tx, sourceID, ids, externals, rankedAt); err != nil {
		return err
	}
	if err := writeCovers(ctx, tx, songIDs, prepared); err != nil {
		return err
	}
	if err := writeAliases(ctx, tx, songIDs, prepared); err != nil {
		return err
	}
	if err := writeDifficulties(ctx, tx, sourceID, songIDs, prepared); err != nil {
		return err
	}
	return db.LinkPoolSongs(ctx, tx, poolID, ids)
}

func writeDifficulties(ctx context.Context, tx pgx.Tx, sourceID string, songIDs map[string]string, prepared []preparedSong) error {
	var owners []string
	var rows []db.DifficultyRow
	for _, p := range prepared {
		id, ok := songIDs[p.row.AudioHash]
		if !ok {
			continue
		}
		owners = append(owners, id)
		for _, entry := range p.difficulties {
			rows = append(rows, db.DifficultyRow{
				SongID:   id,
				Order:    entry.Order,
				Name:     entry.Name,
				Category: entry.Category,
				Rating:   entry.Rating,
				RankedAt: entry.RankedAt,
			})
		}
	}
	return db.ReplaceDifficulties(ctx, tx, sourceID, owners, rows)
}

func writeCovers(ctx context.Context, tx pgx.Tx, songIDs map[string]string, prepared []preparedSong) error {
	var owners, urls []string
	for _, p := range prepared {
		id, ok := songIDs[p.row.AudioHash]
		if !ok || p.coverURL == "" {
			continue
		}
		owners = append(owners, id)
		urls = append(urls, p.coverURL)
	}
	return db.UpsertCovers(ctx, tx, owners, urls)
}

func writeAliases(ctx context.Context, tx pgx.Tx, songIDs map[string]string, prepared []preparedSong) error {
	var owners, values, sources []string
	for _, p := range prepared {
		id, ok := songIDs[p.row.AudioHash]
		if !ok {
			continue
		}
		for _, alias := range p.aliases {
			owners = append(owners, id)
			values = append(values, alias.Value)
			sources = append(sources, alias.Source)
		}
	}
	return db.UpsertSongAliases(ctx, tx, owners, values, sources)
}

func finish(ctx context.Context, tx pgx.Tx, sourceID, poolID string, seen []string, result *Result) error {
	delisted, err := db.DelistMissing(ctx, tx, sourceID, seen)
	if err != nil {
		return err
	}
	pruned, err := db.PruneDelistedFromPool(ctx, tx, poolID, sourceID)
	if err != nil {
		return err
	}
	size, err := db.RefreshPoolCount(ctx, tx, poolID)
	if err != nil {
		return err
	}
	result.Delisted, result.Pruned, result.PoolSize = delisted, pruned, size
	return nil
}

func uniqueByHash(found []RankedMap) []RankedMap {
	seen := make(map[string]struct{}, len(found))
	unique := make([]RankedMap, 0, len(found))
	for _, m := range found {
		hash := strings.ToLower(m.Hash)
		if _, dup := seen[hash]; dup {
			continue
		}
		seen[hash] = struct{}{}
		unique = append(unique, m)
	}
	return unique
}

func namesOf(found []RankedMap, pick func(RankedMap) string) map[string]string {
	byNormalized := make(map[string]string)
	for _, m := range found {
		if name := pick(m); name != "" {
			byNormalized[matching.Normalize(name)] = name
		}
	}
	return byNormalized
}

func externalIDsOf(found []RankedMap) []string {
	ids := make([]string, 0, len(found))
	for _, m := range found {
		ids = append(ids, m.ExternalID)
	}
	return ids
}

func lookup(ids map[string]string, name string) *string {
	if name == "" {
		return nil
	}
	if id, ok := ids[matching.Normalize(name)]; ok {
		return &id
	}
	return nil
}

func positive(value float64) *float64 {
	if value <= 0 {
		return nil
	}
	return &value
}
