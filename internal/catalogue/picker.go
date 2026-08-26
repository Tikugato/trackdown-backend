package catalogue

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

type Warmer interface {
	Warm(ctx context.Context, source, hash string) error
}

type Picker struct {
	pool    *pgxpool.Pool
	sources map[string]RankedSource
	audio   Warmer
}

func NewPicker(pool *pgxpool.Pool, sources []RankedSource, audio Warmer) *Picker {
	byKind := make(map[string]RankedSource, len(sources))
	for _, source := range sources {
		byKind[source.Kind()] = source
	}
	return &Picker{pool: pool, sources: byKind, audio: audio}
}

type playable struct {
	songID     string
	poolID     string
	source     string
	rating     string
	externalID string
	audioHash  string
	title      string
	subtitle   string
	artist     string
	mapper     string
	durationMS int
	bpm        *float64
	rankedAt   *time.Time
	coverURL   string
	beatSaver  string
	pools      string
	aliases    []string
}

func (p *Picker) Pick(ctx context.Context, pools []lobby.PoolPick, count int, seed string) ([]lobby.Track, error) {
	chosen, err := p.draw(ctx, pools, count, seed)
	if err != nil {
		return nil, err
	}
	if len(chosen) == 0 {
		return nil, fmt.Errorf("no playable songs in the selected pools")
	}
	tracks := make([]lobby.Track, 0, len(chosen))
	for _, found := range chosen {
		tracks = append(tracks, p.trackFor(found, len(pools) > 1))
	}
	return tracks, nil
}

const playableColumns = `
		SELECT s.id, d.pool_id, coalesce(src.kind, ''), coalesce(src.rating_kind, 'stars'), coalesce(ss.external_id, ''),
		       s.audio_hash, s.title, coalesce(s.subtitle, ''),
		       coalesce(a.name, ''), coalesce(m.name, ''),
		       s.duration_ms, s.bpm, ss.ranked_at,
		       coalesce(cover.source_url, ''), coalesce(s.beatsaver_id, ''),
		       (SELECT string_agg(pl.name, ', ' ORDER BY pl.name) FROM pool pl WHERE pl.id = ANY(d.pool_ids)),
		       (SELECT array_agg(al.alias_normalized) FROM song_alias al WHERE al.song_id = s.id)
		FROM drawn d
		JOIN song s ON s.id = d.id AND s.audio_hash IS NOT NULL
		JOIN pool p ON p.id = d.pool_id
		LEFT JOIN LATERAL (
			SELECT listed.source_id, listed.external_id, listed.ranked_at
			FROM song_source listed
			WHERE listed.song_id = s.id AND listed.is_current
			ORDER BY listed.source_id = p.source_id DESC
			LIMIT 1
		) ss ON true
		LEFT JOIN source src ON src.id = ss.source_id
		LEFT JOIN artist a ON a.id = s.artist_id
		LEFT JOIN mapper m ON m.id = s.mapper_id
		LEFT JOIN asset cover ON cover.id = s.cover_asset_id`

func (p *Picker) draw(ctx context.Context, pools []lobby.PoolPick, count int, seed string) ([]playable, error) {
	query, args := drawQuery(pools, count, seed)
	return p.load(ctx, query, args...)
}

func (p *Picker) Track(ctx context.Context, poolID, songID string) (lobby.Track, error) {
	found, err := p.load(ctx, `WITH drawn AS (SELECT $2::uuid AS id, $1::uuid AS pool_id, ARRAY[$1::uuid] AS pool_ids)`+playableColumns, poolID, songID)
	if err != nil {
		return lobby.Track{}, err
	}
	if len(found) == 0 {
		return lobby.Track{}, fmt.Errorf("song is not playable")
	}
	return p.trackFor(found[0], false), nil
}

func (p *Picker) load(ctx context.Context, query string, args ...any) ([]playable, error) {
	rows, err := p.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("draw tracks: %w", err)
	}
	defer rows.Close()

	var chosen []playable
	for rows.Next() {
		var found playable
		err := rows.Scan(&found.songID, &found.poolID, &found.source, &found.rating, &found.externalID, &found.audioHash, &found.title, &found.subtitle,
			&found.artist, &found.mapper, &found.durationMS, &found.bpm, &found.rankedAt, &found.coverURL, &found.beatSaver, &found.pools, &found.aliases)
		if err != nil {
			return nil, fmt.Errorf("scan track: %w", err)
		}
		chosen = append(chosen, found)
	}
	return chosen, rows.Err()
}

func (p *Picker) Prepare(ctx context.Context, tracks []lobby.Track, attach lobby.HintSink) {
	go p.warm(ctx, tracks)
	p.enrich(ctx, tracks, attach)
}

func (p *Picker) warm(ctx context.Context, tracks []lobby.Track) {
	if p.audio == nil {
		return
	}
	for _, track := range tracks {
		if ctx.Err() != nil {
			return
		}
		p.audio.Warm(ctx, track.Source, track.AudioHash)
	}
}

func (p *Picker) enrich(ctx context.Context, tracks []lobby.Track, attach lobby.HintSink) {
	for _, track := range tracks {
		if ctx.Err() != nil {
			return
		}
		hint, ok := p.RatingHint(ctx, track)
		if !ok {
			continue
		}
		if err := attach(track.SongID, hint); err != nil {
			return
		}
	}
}

func (p *Picker) RatingHint(ctx context.Context, track lobby.Track) (lobby.Hint, bool) {
	source, ok := p.sources[track.Source]
	if !ok {
		return lobby.Hint{}, false
	}
	difficulties, err := source.Rating(ctx, MapRef{Hash: track.AudioHash, ExternalID: track.ExternalID})
	if err != nil {
		return lobby.Hint{}, false
	}
	label := ratingLabel(difficulties)
	if label == "" {
		return lobby.Hint{}, false
	}
	return lobby.Hint{Kind: track.Rating, Value: label}, true
}

func (p *Picker) trackFor(found playable, pooled bool) lobby.Track {
	sourceName, sourceURL := p.linkFor(found)
	return lobby.Track{
		SongID:     found.songID,
		PoolID:     found.poolID,
		Source:     found.source,
		Rating:     found.rating,
		AudioHash:  found.audioHash,
		ExternalID: found.externalID,
		Duration:   time.Duration(found.durationMS) * time.Millisecond,
		Objective: lobby.TitleObjective{
			Title:      found.title,
			Subtitle:   found.subtitle,
			Artist:     found.artist,
			Mapper:     found.mapper,
			CoverURL:   found.coverURL,
			SourceName: sourceName,
			SourceURL:  sourceURL,
			Candidate:  matching.Candidate{Aliases: found.aliases, Artist: found.artist},
			Available:  hintsFor(found, pooled),
		},
	}
}

func hintsFor(found playable, pooled bool) []lobby.Hint {
	hints := []lobby.Hint{
		{Kind: "duration", Value: (time.Duration(found.durationMS) * time.Millisecond).Round(time.Second).String()},
	}
	if found.bpm != nil {
		hints = append(hints, lobby.Hint{Kind: "bpm", Value: strconv.FormatFloat(*found.bpm, 'f', -1, 64)})
	}
	if found.rankedAt != nil {
		hints = append(hints, lobby.Hint{Kind: "ranked_date", Value: found.rankedAt.Format(time.DateOnly)})
	}
	if found.coverURL != "" {
		hints = append(hints, lobby.Hint{Kind: "cover"})
	}
	if found.mapper != "" {
		hints = append(hints, lobby.Hint{Kind: "mapper", Value: found.mapper})
	}
	if pooled && found.pools != "" {
		hints = append(hints, lobby.Hint{Kind: "pool", Value: found.pools})
	}
	return hints
}

func (p *Picker) linkFor(found playable) (string, string) {
	source, ok := p.sources[found.source]
	if !ok {
		return "", ""
	}
	return source.Link(MapRef{Hash: found.audioHash, ExternalID: found.externalID, BeatSaverID: found.beatSaver})
}
