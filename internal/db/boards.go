package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const MinPoolSongs = 100

var ErrNoProfile = errors.New("no profile for that player")

type BoardFilter struct {
	Since     string
	PoolIDs   []string
	Settings  json.RawMessage
	HintKinds []string
	SongID    string
	Search    string
	WithinMS  int
	FriendsOf string
}

type PointsEntry struct {
	Place    int    `json:"place"`
	PlayerID string `json:"player_id"`
	Name     string `json:"name"`
	Colour   string `json:"colour,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Points   int    `json:"points"`
	Rounds   int    `json:"rounds"`
	Solved   int    `json:"solved"`
	Games    int    `json:"games"`
}

type FastestEntry struct {
	Place    int       `json:"place"`
	PlayerID string    `json:"player_id"`
	Name     string    `json:"name"`
	Colour   string    `json:"colour,omitempty"`
	Avatar   string    `json:"avatar,omitempty"`
	SolvedMS int       `json:"solved_ms"`
	SongID   string    `json:"song_id"`
	Title    string    `json:"title"`
	Artist   string    `json:"artist,omitempty"`
	SetAt    time.Time `json:"set_at"`
}

type FastestSolve struct {
	SolvedMS int       `json:"solved_ms"`
	SongID   string    `json:"song_id"`
	Title    string    `json:"title"`
	Artist   string    `json:"artist,omitempty"`
	SetAt    time.Time `json:"set_at"`
}

type ProfileStats struct {
	Games        int           `json:"games"`
	Rounds       int           `json:"rounds"`
	Solved       int           `json:"solved"`
	Points       int           `json:"points"`
	FirstBloods  int           `json:"first_bloods"`
	MeanSolvedMS int           `json:"mean_solved_ms"`
	HintsAsked   int           `json:"hints_asked"`
	Fastest      *FastestSolve `json:"fastest,omitempty"`
}

type Profile struct {
	PlayerID string       `json:"player_id"`
	Name     string       `json:"name"`
	Colour   string       `json:"colour,omitempty"`
	Avatar   string       `json:"avatar,omitempty"`
	JoinedAt time.Time    `json:"joined_at"`
	Relation string       `json:"relation,omitempty"`
	Stats    ProfileStats `json:"stats"`
}

var pointsOrders = map[string]string{
	"points": "points DESC, solved DESC",
	"solved": "solved DESC, points DESC",
	"rounds": "rounds DESC, points DESC",
	"games":  "games DESC, points DESC",
}

type Clauses struct {
	parts []string
	args  []any
}

func (c *Clauses) Add(template string, arg any) {
	c.args = append(c.args, arg)
	c.parts = append(c.parts, fmt.Sprintf(template, len(c.args)))
}

func (c *Clauses) Next() int {
	return len(c.args) + 1
}

func (c *Clauses) Bind(arg any) string {
	c.args = append(c.args, arg)
	return fmt.Sprintf("$%d", len(c.args))
}

func (c *Clauses) Args() []any {
	return c.args
}

func (c *Clauses) Where() string {
	return strings.Join(c.parts, " AND ")
}

func (c *Clauses) friendsOf(column, playerID string) {
	c.args = append(c.args, playerID)
	me := len(c.args)
	c.parts = append(c.parts, fmt.Sprintf(`(%s = $%d OR %s IN (
		SELECT CASE WHEN f.requester_id = $%d THEN f.addressee_id ELSE f.requester_id END
		FROM friendship f WHERE f.status = 'accepted' AND $%d IN (f.requester_id, f.addressee_id)))`,
		column, me, column, me, me))
}

func (f BoardFilter) rounds() *Clauses {
	c := &Clauses{parts: []string{"r.ended_at IS NOT NULL"}}
	c.Add("g.smallest_pool >= $%d", MinPoolSongs)
	if f.Since != "" {
		c.Add("r.ended_at >= date_trunc($%d, now())", f.Since)
	}
	if len(f.PoolIDs) > 0 {
		c.Add("r.pool_id = ANY($%d::uuid[])", f.PoolIDs)
	}
	if f.Settings != nil {
		c.Add("g.settings @> $%d::jsonb", string(f.Settings))
	}
	if f.HintKinds != nil {
		c.Add("(SELECT coalesce(array_agg(h.kind ORDER BY h.kind), '{}') FROM round_hint h WHERE h.round_id = r.id AND "+hintsUpToSolve("r", "rr")+") = $%d::text[]", f.HintKinds)
	}
	if f.SongID != "" {
		c.Add("r.song_id = $%d", f.SongID)
	}
	if f.FriendsOf != "" {
		c.friendsOf("rr.player_id", f.FriendsOf)
	}
	return c
}

func hintsUpToSolve(round, result string) string {
	return fmt.Sprintf("(%s.solved_ms IS NULL OR h.revealed_at <= %s.started_at + %s.solved_ms * interval '1 millisecond')", result, round, result)
}

func LikePattern(search string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search)
	return "%" + escaped + "%"
}

func PointsBoard(ctx context.Context, q Queryer, f BoardFilter, sort string, limit, offset int) ([]PointsEntry, error) {
	order, ok := pointsOrders[sort]
	if !ok {
		order = pointsOrders["points"]
	}
	c := f.rounds()
	search := "true"
	if f.Search != "" {
		search = fmt.Sprintf("p.display_name ILIKE $%d", c.Next())
		c.args = append(c.args, LikePattern(f.Search))
	}
	query := fmt.Sprintf(`
		WITH scored AS (
			SELECT rr.player_id, sum(rr.points) AS points, count(*) AS rounds,
			       count(*) FILTER (WHERE rr.correct) AS solved, count(DISTINCT r.game_id) AS games
			FROM round_result rr
			JOIN round r ON r.id = rr.round_id
			JOIN game g ON g.id = r.game_id
			JOIN player p ON p.id = rr.player_id AND NOT p.is_guest
			WHERE %s
			GROUP BY rr.player_id
		), placed AS (
			SELECT s.*, rank() OVER (ORDER BY %s) AS place FROM scored s
		)
		SELECT p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), c.player_id,
		       c.points, c.rounds, c.solved, c.games, c.place
		FROM placed c
		JOIN player p ON p.id = c.player_id
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE %s
		ORDER BY c.place, p.display_name
		LIMIT $%d OFFSET $%d`, c.Where(), order, search, c.Next(), c.Next()+1)
	rows, err := q.Query(ctx, query, append(c.args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("points board: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PointsEntry, error) {
		var entry PointsEntry
		err := row.Scan(&entry.Name, &entry.Colour, &entry.Avatar, &entry.PlayerID,
			&entry.Points, &entry.Rounds, &entry.Solved, &entry.Games, &entry.Place)
		return entry, err
	})
}

func FastestBoard(ctx context.Context, q Queryer, f BoardFilter, limit, offset int) ([]FastestEntry, error) {
	c := f.rounds()
	search := "true"
	if f.Search != "" {
		search = fmt.Sprintf("(p.display_name ILIKE $%d OR s.title ILIKE $%d)", c.Next(), c.Next())
		c.args = append(c.args, LikePattern(f.Search))
	}
	query := fmt.Sprintf(`
		WITH best AS (
			SELECT DISTINCT ON (rr.player_id) rr.player_id, rr.solved_ms, r.song_id, r.ended_at
			FROM round_result rr
			JOIN round r ON r.id = rr.round_id
			JOIN game g ON g.id = r.game_id
			JOIN player p ON p.id = rr.player_id AND NOT p.is_guest
			WHERE rr.correct AND %s
			ORDER BY rr.player_id, rr.solved_ms, r.ended_at DESC
		), placed AS (
			SELECT b.*, rank() OVER (ORDER BY b.solved_ms, b.ended_at) AS place FROM best b
		)
		SELECT p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), c.player_id,
		       c.solved_ms, c.song_id, s.title, coalesce(ar.name, ''), c.ended_at, c.place
		FROM placed c
		JOIN player p ON p.id = c.player_id
		JOIN song s ON s.id = c.song_id
		LEFT JOIN artist ar ON ar.id = s.artist_id
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE %s
		ORDER BY c.place, p.display_name
		LIMIT $%d OFFSET $%d`, c.Where(), search, c.Next(), c.Next()+1)
	rows, err := q.Query(ctx, query, append(c.args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("fastest board: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (FastestEntry, error) {
		var entry FastestEntry
		err := row.Scan(&entry.Name, &entry.Colour, &entry.Avatar, &entry.PlayerID,
			&entry.SolvedMS, &entry.SongID, &entry.Title, &entry.Artist, &entry.SetAt, &entry.Place)
		return entry, err
	})
}

func PlayerProfile(ctx context.Context, q Queryer, playerID string, f BoardFilter) (Profile, error) {
	profile := Profile{PlayerID: playerID}
	err := q.QueryRow(ctx, `
		SELECT p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), p.created_at
		FROM player p
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE p.id = $1 AND NOT p.is_guest`, playerID).
		Scan(&profile.Name, &profile.Colour, &profile.Avatar, &profile.JoinedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{}, ErrNoProfile
	}
	if err != nil {
		return Profile{}, fmt.Errorf("profile: %w", err)
	}
	profile.Stats, err = profileStats(ctx, q, playerID, f)
	return profile, err
}

func profileStats(ctx context.Context, q Queryer, playerID string, f BoardFilter) (ProfileStats, error) {
	c := f.rounds()
	c.Add("rr.player_id = $%d", playerID)
	query := fmt.Sprintf(`
		WITH mine AS (
			SELECT rr.round_id, rr.correct, rr.solved_ms, rr.points, rr.placement, r.song_id, r.game_id, r.started_at, r.ended_at
			FROM round_result rr
			JOIN round r ON r.id = rr.round_id
			JOIN game g ON g.id = r.game_id
			WHERE %s
		), totals AS (
			SELECT count(DISTINCT game_id) AS games, count(*) AS rounds,
			       count(*) FILTER (WHERE correct) AS solved, coalesce(sum(points), 0) AS points,
			       count(*) FILTER (WHERE placement = 1) AS first_bloods,
			       coalesce(avg(solved_ms) FILTER (WHERE correct), 0)::int AS mean_ms
			FROM mine
		), asked AS (
			SELECT count(*) AS hints FROM round_hint h
			JOIN mine m ON m.round_id = h.round_id
			WHERE h.triggered_by_player_id = $%d AND `+hintsUpToSolve("m", "m")+`
		), fastest AS (
			SELECT m.solved_ms, m.song_id, s.title, coalesce(a.name, '') AS artist, m.ended_at
			FROM mine m
			JOIN song s ON s.id = m.song_id
			LEFT JOIN artist a ON a.id = s.artist_id
			WHERE m.correct
			ORDER BY m.solved_ms, m.ended_at DESC
			LIMIT 1
		)
		SELECT t.games, t.rounds, t.solved, t.points, t.first_bloods, t.mean_ms, k.hints,
		       f.solved_ms, f.song_id, f.title, f.artist, f.ended_at
		FROM totals t
		CROSS JOIN asked k
		LEFT JOIN fastest f ON true`, c.Where(), len(c.args))

	var stats ProfileStats
	var solvedMS *int
	var songID, title, artist *string
	var setAt *time.Time
	err := q.QueryRow(ctx, query, c.args...).Scan(
		&stats.Games, &stats.Rounds, &stats.Solved, &stats.Points, &stats.FirstBloods, &stats.MeanSolvedMS,
		&stats.HintsAsked, &solvedMS, &songID, &title, &artist, &setAt)
	if err != nil {
		return ProfileStats{}, fmt.Errorf("profile stats: %w", err)
	}
	if solvedMS != nil {
		stats.Fastest = &FastestSolve{SolvedMS: *solvedMS, SongID: *songID, Title: *title, Artist: *artist, SetAt: *setAt}
	}
	return stats, nil
}
