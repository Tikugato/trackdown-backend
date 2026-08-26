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
	pool      *pgxpool.Pool
	source    RankedSource
	beatSaver *BeatSaverClient
	log       *slog.Logger
	ready     atomic.Bool
}

func NewSyncer(pool *pgxpool.Pool, source RankedSource, beatSaver *BeatSaverClient, log *slog.Logger) *Syncer {
	return &Syncer{pool: pool, source: source, beatSaver: beatSaver, log: log.With("source", source.Kind())}
}

func (s *Syncer) Source() RankedSource {
	return s.source
}

func (s *Syncer) Reconcile(ctx context.Context) (Result, error) {
	var ranked []RankedMap
	err := s.source.EachRanked(ctx, false, func(page []RankedMap) (bool, error) {
		ranked = append(ranked, page...)
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	return s.persist(ctx, ranked, true)
}

func (s *Syncer) Incremental(ctx context.Context) (Result, error) {
	known, err := s.currentExternalIDs(ctx)
	if err != nil {
		return Result{}, err
	}
	var fresh []RankedMap
	err = s.source.EachRanked(ctx, true, func(page []RankedMap) (bool, error) {
		newOnes := unknownOnly(page, known)
		fresh = append(fresh, newOnes...)
		return len(newOnes) > 0, nil
	})
	if err != nil {
		return Result{}, err
	}
	if len(fresh) == 0 {
		return Result{}, nil
	}
	return s.persist(ctx, fresh, false)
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

func hashesOf(maps []RankedMap) []string {
	hashes := make([]string, 0, len(maps))
	for _, m := range maps {
		hashes = append(hashes, m.Hash)
	}
	return hashes
}

func (s *Syncer) persist(ctx context.Context, found []RankedMap, reconcile bool) (Result, error) {
	resolved, err := s.beatSaver.MapsByHash(ctx, hashesOf(found))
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
	rows, skipped, err := buildRows(ctx, tx, found, resolved)
	if err != nil {
		return Result{}, err
	}
	if err := writeRows(ctx, tx, sourceID, poolID, rows); err != nil {
		return Result{}, err
	}
	result := Result{Scanned: len(found), Stored: len(rows), Skipped: skipped}
	if err := finish(ctx, tx, sourceID, poolID, found, reconcile, &result); err != nil {
		return Result{}, err
	}
	return result, tx.Commit(ctx)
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

func buildRows(ctx context.Context, tx pgx.Tx, found []RankedMap, resolved map[string]BeatSaverMap) ([]preparedSong, int, error) {
	artistIDs, err := db.UpsertNames(ctx, tx, db.ArtistTable, namesOf(found, resolved, artistNameFor))
	if err != nil {
		return nil, 0, err
	}
	mapperIDs, err := db.UpsertNames(ctx, tx, db.MapperTable, namesOf(found, resolved, mapperNameFor))
	if err != nil {
		return nil, 0, err
	}
	var rows []preparedSong
	skipped := 0
	for _, m := range found {
		row, ok := songRow(m, resolved, artistIDs, mapperIDs)
		if !ok {
			skipped++
			continue
		}
		rows = append(rows, row)
	}
	return rows, skipped, nil
}

func songRow(m RankedMap, resolved map[string]BeatSaverMap, artistIDs, mapperIDs map[string]string) (preparedSong, bool) {
	hash := strings.ToLower(m.Hash)
	details, found := resolved[hash]
	duration := firstPositive(time.Duration(details.Metadata.Duration)*time.Second, m.Duration)
	title := firstNonEmpty(m.Title, details.Metadata.SongName)
	if !found || duration <= 0 || title == "" {
		return preparedSong{}, false
	}
	artist := artistNameFor(m, resolved)
	subtitle := firstNonEmpty(m.Subtitle, details.Metadata.SongSubName)
	row := db.SongRow{
		AudioHash:   hash,
		Title:       title,
		Subtitle:    db.Optional(subtitle),
		ArtistID:    lookup(artistIDs, artist),
		MapperID:    lookup(mapperIDs, mapperNameFor(m, resolved)),
		BeatSaverID: db.Optional(firstNonEmpty(m.BeatSaverID, details.ID)),
		BPM:         positive(firstPositive(m.BPM, details.Metadata.BPM)),
		DurationMS:  int(duration / time.Millisecond),
		ExternalID:  m.ExternalID,
		RankedAt:    m.RankedAt(),
	}
	cover := firstNonEmpty(m.CoverURL, details.versionFor(hash).CoverURL)
	return preparedSong{row: row, coverURL: cover, difficulties: m.Difficulties, aliases: matching.Aliases(matching.Song{
		Title:    title,
		Subtitle: subtitle,
		Artist:   artist,
	})}, true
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

func finish(ctx context.Context, tx pgx.Tx, sourceID, poolID string, found []RankedMap, reconcile bool, result *Result) error {
	if reconcile {
		delisted, err := db.DelistMissing(ctx, tx, sourceID, externalIDsOf(found))
		if err != nil {
			return err
		}
		pruned, err := db.PruneDelistedFromPool(ctx, tx, poolID, sourceID)
		if err != nil {
			return err
		}
		result.Delisted, result.Pruned = delisted, pruned
	}
	size, err := db.RefreshPoolCount(ctx, tx, poolID)
	if err != nil {
		return err
	}
	result.PoolSize = size
	return nil
}

func artistNameFor(m RankedMap, resolved map[string]BeatSaverMap) string {
	return firstNonEmpty(m.Artist, resolved[strings.ToLower(m.Hash)].Metadata.SongAuthorName)
}

func mapperNameFor(m RankedMap, resolved map[string]BeatSaverMap) string {
	return firstNonEmpty(m.Mapper, resolved[strings.ToLower(m.Hash)].Metadata.LevelAuthorName)
}

func namesOf(found []RankedMap, resolved map[string]BeatSaverMap, pick func(RankedMap, map[string]BeatSaverMap) string) map[string]string {
	byNormalized := make(map[string]string)
	for _, m := range found {
		if name := pick(m, resolved); name != "" {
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

func firstPositive[T ~float64 | ~int64](values ...T) T {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
