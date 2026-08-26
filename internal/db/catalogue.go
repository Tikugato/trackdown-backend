package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type nameTable string

const (
	ArtistTable nameTable = "artist"
	MapperTable nameTable = "mapper"
)

type SongRow struct {
	AudioHash   string
	Title       string
	Subtitle    *string
	ArtistID    *string
	MapperID    *string
	BeatSaverID *string
	BPM         *float64
	DurationMS  int
	ExternalID  string
	RankedAt    *time.Time
}

func Optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func SourceIDByKind(ctx context.Context, tx Queryer, kind string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `SELECT id FROM source WHERE kind = $1`, kind).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("source %q: %w", kind, err)
	}
	return id, nil
}

func EnsurePool(ctx context.Context, tx Queryer, slug, name, description, kind, sourceID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		INSERT INTO pool (id, slug, name, description, kind, source_id, is_public)
		VALUES ($1, $2, $3, $4, $5, $6, true)
		ON CONFLICT (slug) DO UPDATE SET name = EXCLUDED.name, description = EXCLUDED.description
		RETURNING id`,
		NewID(), slug, name, description, kind, sourceID).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("ensure pool %q: %w", slug, err)
	}
	return id, nil
}

func UpsertNames(ctx context.Context, tx Queryer, table nameTable, byNormalized map[string]string) (map[string]string, error) {
	ids := make([]string, 0, len(byNormalized))
	names := make([]string, 0, len(byNormalized))
	normalized := make([]string, 0, len(byNormalized))
	for key, display := range byNormalized {
		ids = append(ids, NewID())
		names = append(names, display)
		normalized = append(normalized, key)
	}

	query := fmt.Sprintf(`
		INSERT INTO %s (id, name, name_normalized)
		SELECT unnest($1::uuid[]), unnest($2::text[]), unnest($3::text[])
		ON CONFLICT (name_normalized) DO UPDATE SET name = EXCLUDED.name
		RETURNING id, name_normalized`, table)

	rows, err := tx.Query(ctx, query, ids, names, normalized)
	if err != nil {
		return nil, fmt.Errorf("upsert %s: %w", table, err)
	}
	return collectIDsByKey(rows, string(table))
}

func collectIDsByKey(rows pgx.Rows, label string) (map[string]string, error) {
	defer rows.Close()
	byKey := make(map[string]string)
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, fmt.Errorf("scan %s: %w", label, err)
		}
		byKey[key] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", label, err)
	}
	return byKey, nil
}

type songColumns struct {
	ids          []string
	hashes       []string
	titles       []string
	subtitles    []*string
	artistIDs    []*string
	mapperIDs    []*string
	beatsaverIDs []*string
	bpms         []*float64
	durations    []int32
}

func columnsOf(rows []SongRow) songColumns {
	columns := songColumns{}
	for _, row := range rows {
		columns.ids = append(columns.ids, NewID())
		columns.hashes = append(columns.hashes, row.AudioHash)
		columns.titles = append(columns.titles, row.Title)
		columns.subtitles = append(columns.subtitles, row.Subtitle)
		columns.artistIDs = append(columns.artistIDs, row.ArtistID)
		columns.mapperIDs = append(columns.mapperIDs, row.MapperID)
		columns.beatsaverIDs = append(columns.beatsaverIDs, row.BeatSaverID)
		columns.bpms = append(columns.bpms, row.BPM)
		columns.durations = append(columns.durations, int32(row.DurationMS))
	}
	return columns
}

func UpsertSongs(ctx context.Context, tx Queryer, rows []SongRow) (map[string]string, error) {
	c := columnsOf(rows)
	result, err := tx.Query(ctx, `
		INSERT INTO song (id, audio_hash, title, subtitle, artist_id, mapper_id, beatsaver_id, bpm, duration_ms, last_seen_at)
		SELECT unnest($1::uuid[]), unnest($2::text[]), unnest($3::text[]), unnest($4::text[]),
		       unnest($5::uuid[]), unnest($6::uuid[]), unnest($7::text[]), unnest($8::numeric[]),
		       unnest($9::int[]), now()
		ON CONFLICT (audio_hash) DO UPDATE SET
			title = EXCLUDED.title,
			subtitle = EXCLUDED.subtitle,
			artist_id = EXCLUDED.artist_id,
			mapper_id = EXCLUDED.mapper_id,
			beatsaver_id = EXCLUDED.beatsaver_id,
			bpm = EXCLUDED.bpm,
			duration_ms = EXCLUDED.duration_ms,
			last_seen_at = now()
		RETURNING id, audio_hash`,
		c.ids, c.hashes, c.titles, c.subtitles, c.artistIDs, c.mapperIDs, c.beatsaverIDs, c.bpms, c.durations)
	if err != nil {
		return nil, fmt.Errorf("upsert songs: %w", err)
	}
	return collectIDsByKey(result, "song")
}

func UpsertSongSources(ctx context.Context, tx Queryer, sourceID string, songIDs, externalIDs []string, rankedAt []*time.Time) error {
	ids := make([]string, len(songIDs))
	for i := range ids {
		ids[i] = NewID()
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO song_source (id, song_id, source_id, external_id, is_current, delisted_at, ranked_at)
		SELECT unnest($1::uuid[]), unnest($2::uuid[]), $3, unnest($4::text[]), true, NULL, unnest($5::timestamptz[])
		ON CONFLICT (source_id, external_id) DO UPDATE SET
			song_id = EXCLUDED.song_id,
			is_current = true,
			delisted_at = NULL,
			ranked_at = coalesce(EXCLUDED.ranked_at, song_source.ranked_at)`,
		ids, songIDs, sourceID, externalIDs, rankedAt)
	if err != nil {
		return fmt.Errorf("upsert song sources: %w", err)
	}
	return nil
}

type DifficultyRow struct {
	SongID   string
	Order    int
	Name     string
	Category string
	Rating   float64
	RankedAt *time.Time
}

func ReplaceDifficulties(ctx context.Context, tx Queryer, sourceID string, songIDs []string, rows []DifficultyRow) error {
	if len(songIDs) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM song_difficulty WHERE source_id = $1 AND song_id = ANY($2::uuid[])`, sourceID, songIDs); err != nil {
		return fmt.Errorf("clear difficulties: %w", err)
	}
	songs := make([]string, 0, len(rows))
	orders := make([]int16, 0, len(rows))
	names := make([]string, 0, len(rows))
	categories := make([]string, 0, len(rows))
	ratings := make([]float64, 0, len(rows))
	rankedAt := make([]*time.Time, 0, len(rows))
	for _, row := range rows {
		songs = append(songs, row.SongID)
		orders = append(orders, int16(row.Order))
		names = append(names, row.Name)
		categories = append(categories, row.Category)
		ratings = append(ratings, row.Rating)
		rankedAt = append(rankedAt, row.RankedAt)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO song_difficulty (song_id, source_id, difficulty, name, category, rating, ranked_at)
		SELECT unnest($2::uuid[]), $1, unnest($3::smallint[]), unnest($4::text[]), unnest($5::text[]),
		       unnest($6::numeric[]), unnest($7::timestamptz[])
		ON CONFLICT (song_id, source_id, difficulty, category) DO UPDATE SET
			name = EXCLUDED.name, rating = EXCLUDED.rating, ranked_at = EXCLUDED.ranked_at, refreshed_at = now()`,
		sourceID, songs, orders, names, categories, ratings, rankedAt)
	if err != nil {
		return fmt.Errorf("write difficulties: %w", err)
	}
	return nil
}

func LinkPoolSongs(ctx context.Context, tx Queryer, poolID string, songIDs []string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO pool_song (pool_id, song_id)
		SELECT $1, unnest($2::uuid[])
		ON CONFLICT DO NOTHING`, poolID, songIDs)
	if err != nil {
		return fmt.Errorf("link pool songs: %w", err)
	}
	return nil
}

func DelistMissing(ctx context.Context, tx Queryer, sourceID string, currentExternalIDs []string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE song_source SET is_current = false, delisted_at = now()
		WHERE source_id = $1 AND is_current
		  AND NOT EXISTS (SELECT 1 FROM unnest($2::text[]) AS kept(external_id) WHERE kept.external_id = song_source.external_id)`,
		sourceID, currentExternalIDs)
	if err != nil {
		return 0, fmt.Errorf("delist missing: %w", err)
	}
	return tag.RowsAffected(), nil
}

func PruneDelistedFromPool(ctx context.Context, tx Queryer, poolID, sourceID string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM pool_song ps
		WHERE ps.pool_id = $1
		  AND NOT EXISTS (
			SELECT 1 FROM song_source ss
			WHERE ss.song_id = ps.song_id AND ss.source_id = $2 AND ss.is_current
		  )`, poolID, sourceID)
	if err != nil {
		return 0, fmt.Errorf("prune delisted from pool: %w", err)
	}
	return tag.RowsAffected(), nil
}

func RefreshPoolCount(ctx context.Context, tx Queryer, poolID string) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `
		UPDATE pool SET song_count = (SELECT count(*) FROM pool_song WHERE pool_id = $1)
		WHERE id = $1 RETURNING song_count`, poolID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("refresh pool count: %w", err)
	}
	return count, nil
}

func KnownExternalIDs(ctx context.Context, tx Queryer, sourceID string) (map[string]struct{}, error) {
	rows, err := tx.Query(ctx, `SELECT external_id FROM song_source WHERE source_id = $1 AND is_current`, sourceID)
	if err != nil {
		return nil, fmt.Errorf("known external ids: %w", err)
	}
	defer rows.Close()
	known := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan external id: %w", err)
		}
		known[id] = struct{}{}
	}
	return known, rows.Err()
}

func UpsertSongAliases(ctx context.Context, tx Queryer, songIDs, values, sources []string) error {
	if len(songIDs) == 0 {
		return nil
	}
	ids := make([]string, len(songIDs))
	for i := range ids {
		ids[i] = NewID()
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO song_alias (id, song_id, alias_normalized, source)
		SELECT unnest($1::uuid[]), unnest($2::uuid[]), unnest($3::text[]), unnest($4::text[])
		ON CONFLICT (song_id, alias_normalized) DO NOTHING`,
		ids, songIDs, values, sources)
	if err != nil {
		return fmt.Errorf("upsert song aliases: %w", err)
	}
	return nil
}

type AudioLedger struct {
	q Queryer
}

func NewAudioLedger(q Queryer) AudioLedger {
	return AudioLedger{q: q}
}

func (l AudioLedger) SetAudioCached(ctx context.Context, hash string, cached bool) error {
	_, err := l.q.Exec(ctx, `
		UPDATE song SET audio_cached = $2, audio_cached_at = CASE WHEN $2 THEN now() ELSE NULL END
		WHERE audio_hash = $1`, hash, cached)
	if err != nil {
		return fmt.Errorf("set audio_cached for %s: %w", hash, err)
	}
	return nil
}

func (l AudioLedger) ReconcileAudioCached(ctx context.Context, cachedHashes []string) (int64, error) {
	tag, err := l.q.Exec(ctx, `
		UPDATE song SET
			audio_cached = (audio_hash = ANY($1::text[])),
			audio_cached_at = CASE WHEN audio_hash = ANY($1::text[]) THEN coalesce(audio_cached_at, now()) ELSE NULL END
		WHERE audio_cached <> (audio_hash = ANY($1::text[]))`, cachedHashes)
	if err != nil {
		return 0, fmt.Errorf("reconcile audio_cached: %w", err)
	}
	return tag.RowsAffected(), nil
}

type Suggestion struct {
	Title  string `json:"title"`
	Artist string `json:"artist"`
}

func SuggestTitles(ctx context.Context, q Queryer, normalized string, limit int) ([]Suggestion, error) {
	rows, err := q.Query(ctx, `
		SELECT title, artist
		FROM (
			SELECT s.title, a.name AS artist, 0 AS closeness, position($2 in al.alias_normalized) AS at
			FROM song_alias al
			JOIN song s ON s.id = al.song_id
			JOIN artist a ON a.id = s.artist_id
			WHERE al.alias_normalized LIKE $1
			UNION ALL
			SELECT s.title, a.name, 1, position($2 in a.name_normalized)
			FROM artist a
			JOIN song s ON s.artist_id = a.id
			WHERE a.name_normalized LIKE $1
		) matched
		GROUP BY title, artist
		ORDER BY min(closeness), min(at), title
		LIMIT $3`, LikePattern(normalized), normalized, limit)
	if err != nil {
		return nil, fmt.Errorf("suggest titles: %w", err)
	}
	defer rows.Close()

	suggestions := []Suggestion{}
	for rows.Next() {
		var found Suggestion
		if err := rows.Scan(&found.Title, &found.Artist); err != nil {
			return nil, fmt.Errorf("scan suggestion: %w", err)
		}
		suggestions = append(suggestions, found)
	}
	return suggestions, rows.Err()
}

type PoolInfo struct {
	ID          string   `json:"id"`
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Kind        string   `json:"kind"`
	SongCount   int      `json:"song_count"`
	Rating      string   `json:"rating"`
	RatingMin   float64  `json:"rating_min"`
	RatingMax   float64  `json:"rating_max"`
	Categories  []string `json:"categories"`
}

func ListPools(ctx context.Context, q Queryer) ([]PoolInfo, error) {
	rows, err := q.Query(ctx, `
		SELECT p.id, p.slug, p.name, p.description, p.kind, p.song_count,
		       coalesce(src.rating_kind, 'stars'), coalesce(spread.low, 0), coalesce(spread.high, 0), coalesce(spread.categories, '{}')
		FROM pool p
		LEFT JOIN source src ON src.id = p.source_id
		LEFT JOIN LATERAL (
			SELECT min(sd.rating) AS low, max(sd.rating) AS high,
			       array_remove(array_agg(DISTINCT sd.category ORDER BY sd.category), '') AS categories
			FROM song_difficulty sd
			JOIN pool_song ps ON ps.song_id = sd.song_id AND ps.pool_id = p.id
			WHERE sd.source_id = p.source_id
		) spread ON true
		WHERE p.is_public AND p.song_count > 0
		ORDER BY p.song_count DESC, p.name`)
	if err != nil {
		return nil, fmt.Errorf("list pools: %w", err)
	}
	defer rows.Close()

	pools := []PoolInfo{}
	for rows.Next() {
		var found PoolInfo
		err := rows.Scan(&found.ID, &found.Slug, &found.Name, &found.Description,
			&found.Kind, &found.SongCount, &found.Rating, &found.RatingMin, &found.RatingMax, &found.Categories)
		if err != nil {
			return nil, fmt.Errorf("scan pool: %w", err)
		}
		pools = append(pools, found)
	}
	return pools, rows.Err()
}

const minimumRankedRounds = 30

type LeaderboardEntry struct {
	Place        int     `json:"place"`
	PlayerID     string  `json:"player_id"`
	Name         string  `json:"name"`
	Colour       string  `json:"colour,omitempty"`
	Avatar       string  `json:"avatar,omitempty"`
	RankedRounds int     `json:"ranked_rounds"`
	RankedSolved int     `json:"ranked_solved"`
	Rating       float64 `json:"rating"`
}

func Leaderboard(ctx context.Context, q Queryer, poolID string, limit, offset int) ([]LeaderboardEntry, error) {
	rows, err := q.Query(ctx, `
		SELECT p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), s.player_id,
		       s.ranked_rounds, s.ranked_solved, s.rating,
		       rank() OVER (ORDER BY s.rating DESC, s.ranked_solved DESC)
		FROM player_pool_stat s
		JOIN player p ON p.id = s.player_id
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE s.pool_id = $1 AND s.ranked_rounds >= $2
		ORDER BY s.rating DESC, s.ranked_solved DESC
		LIMIT $3 OFFSET $4`, poolID, minimumRankedRounds, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("leaderboard: %w", err)
	}
	defer rows.Close()

	board := []LeaderboardEntry{}
	for rows.Next() {
		var entry LeaderboardEntry
		err := rows.Scan(&entry.Name, &entry.Colour, &entry.Avatar, &entry.PlayerID,
			&entry.RankedRounds, &entry.RankedSolved, &entry.Rating, &entry.Place)
		if err != nil {
			return nil, fmt.Errorf("scan leaderboard row: %w", err)
		}
		board = append(board, entry)
	}
	return board, rows.Err()
}

func UpsertCovers(ctx context.Context, tx Queryer, songIDs, urls []string) error {
	if len(songIDs) == 0 {
		return nil
	}
	ids := make([]string, len(songIDs))
	for i := range ids {
		ids[i] = NewID()
	}
	_, err := tx.Exec(ctx, `
		WITH incoming AS (
			SELECT unnest($1::uuid[]) AS asset_id, unnest($2::uuid[]) AS song_id, unnest($3::text[]) AS url
		), stored AS (
			INSERT INTO asset (id, kind, source_url)
			SELECT DISTINCT ON (url) asset_id, 'song_cover', url FROM incoming
			ON CONFLICT (source_url) WHERE source_url IS NOT NULL
			DO UPDATE SET source_url = EXCLUDED.source_url
			RETURNING id, source_url
		)
		UPDATE song SET cover_asset_id = stored.id
		FROM stored
		JOIN incoming ON incoming.url = stored.source_url
		WHERE song.id = incoming.song_id
		  AND song.cover_asset_id IS DISTINCT FROM stored.id`,
		ids, songIDs, urls)
	if err != nil {
		return fmt.Errorf("upsert covers: %w", err)
	}
	return nil
}
