package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type PlayerRow struct {
	ID      string
	Name    string
	Colour  string
	IsGuest bool
}

type Challenge struct {
	ID           string
	PoolID       string
	SongID       string
	Date         string
	ClipOffsetMS int
}

type Attempt struct {
	ChallengeID  string
	PlayerID     string
	Step         int
	Solved       bool
	ClipLengthMS int
	Pattern      string
	Guesses      []string
	Hints        []string
	StartedAt    time.Time
	CompletedAt  *time.Time
}

type DailyEntry struct {
	Place     int    `json:"place"`
	PlayerID  string `json:"player_id"`
	Name      string `json:"name"`
	Colour    string `json:"colour,omitempty"`
	Avatar    string `json:"avatar,omitempty"`
	Points    int    `json:"points"`
	Played    int    `json:"played"`
	Solved    int    `json:"solved"`
	Hints     int    `json:"hints"`
	FastestMS int    `json:"fastest_ms"`

	SolvedAt *time.Time `json:"solved_at,omitempty"`
}

type DailyHistoryEntry struct {
	Date         string `json:"date"`
	PoolID       string `json:"pool_id"`
	PoolName     string `json:"pool_name"`
	SongID       string `json:"song_id"`
	Title        string `json:"title"`
	Subtitle     string `json:"subtitle,omitempty"`
	Artist       string `json:"artist,omitempty"`
	CoverURL     string `json:"cover_url,omitempty"`
	Played       bool   `json:"played"`
	Solved       bool   `json:"solved"`
	ClipLengthMS int    `json:"clip_length_ms"`
	Pattern      string `json:"pattern"`
	Hints        int    `json:"hints"`
	Points       int    `json:"points"`
}

type DailyBucket struct {
	ClipLengthMS int `json:"clip_length_ms"`
	Count        int `json:"count"`
}

type Distribution struct {
	Solved []DailyBucket `json:"solved"`
	Missed int           `json:"missed"`
}

func DailyDistribution(ctx context.Context, q Queryer, challengeID string) (Distribution, error) {
	rows, err := q.Query(ctx, `
		SELECT solved, clip_length_ms, count(*)
		FROM daily_attempt
		WHERE daily_challenge_id = $1 AND completed_at IS NOT NULL
		GROUP BY solved, clip_length_ms
		ORDER BY clip_length_ms`, challengeID)
	if err != nil {
		return Distribution{}, fmt.Errorf("daily distribution: %w", err)
	}
	defer rows.Close()

	dist := Distribution{Solved: []DailyBucket{}}
	for rows.Next() {
		var solved bool
		var ms, count int
		if err := rows.Scan(&solved, &ms, &count); err != nil {
			return Distribution{}, fmt.Errorf("scan daily bucket: %w", err)
		}
		if solved {
			dist.Solved = append(dist.Solved, DailyBucket{ClipLengthMS: ms, Count: count})
		} else {
			dist.Missed += count
		}
	}
	return dist, rows.Err()
}

func UpsertPlayers(ctx context.Context, q Queryer, players []PlayerRow) error {
	ids := make([]string, 0, len(players))
	names := make([]string, 0, len(players))
	colours := make([]*string, 0, len(players))
	guests := make([]bool, 0, len(players))
	for _, who := range players {
		ids = append(ids, who.ID)
		names = append(names, who.Name)
		colours = append(colours, Optional(who.Colour))
		guests = append(guests, who.IsGuest)
	}
	_, err := q.Exec(ctx, `
		INSERT INTO player (id, display_name, colour, is_guest, last_seen_at)
		SELECT unnest($1::uuid[]), unnest($2::text[]), unnest($3::text[]), unnest($4::bool[]), now()
		ON CONFLICT (id) DO UPDATE SET
			display_name = EXCLUDED.display_name,
			colour = coalesce(EXCLUDED.colour, player.colour),
			last_seen_at = now()`,
		ids, names, colours, guests)
	if err != nil {
		return fmt.Errorf("upsert players: %w", err)
	}
	return nil
}

func FindChallenge(ctx context.Context, q Queryer, poolID, date string) (Challenge, bool, error) {
	found := Challenge{PoolID: poolID, Date: date}
	err := q.QueryRow(ctx, `
		SELECT id, song_id, clip_offset_ms FROM daily_challenge
		WHERE pool_id = $1 AND challenge_date = $2::date`, poolID, date).
		Scan(&found.ID, &found.SongID, &found.ClipOffsetMS)
	if errors.Is(err, pgx.ErrNoRows) {
		return Challenge{}, false, nil
	}
	if err != nil {
		return Challenge{}, false, fmt.Errorf("find daily challenge: %w", err)
	}
	return found, true, nil
}

func CreateChallenge(ctx context.Context, q Queryer, challenge Challenge) error {
	_, err := q.Exec(ctx, `
		INSERT INTO daily_challenge (id, challenge_date, pool_id, song_id, clip_offset_ms)
		VALUES ($1, $2::date, $3, $4, $5)
		ON CONFLICT (pool_id, challenge_date) DO NOTHING`,
		challenge.ID, challenge.Date, challenge.PoolID, challenge.SongID, challenge.ClipOffsetMS)
	if err != nil {
		return fmt.Errorf("create daily challenge: %w", err)
	}
	return nil
}

func FindAttempt(ctx context.Context, q Queryer, challengeID, playerID string) (Attempt, bool, error) {
	found := Attempt{ChallengeID: challengeID, PlayerID: playerID}
	err := q.QueryRow(ctx, `
		SELECT attempts_used, solved, clip_length_ms, guess_pattern, guesses, hints, started_at, completed_at
		FROM daily_attempt WHERE daily_challenge_id = $1 AND player_id = $2`, challengeID, playerID).
		Scan(&found.Step, &found.Solved, &found.ClipLengthMS, &found.Pattern, &found.Guesses, &found.Hints, &found.StartedAt, &found.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Attempt{}, false, nil
	}
	if err != nil {
		return Attempt{}, false, fmt.Errorf("find daily attempt: %w", err)
	}
	return found, true, nil
}

func SaveAttempt(ctx context.Context, q Queryer, attempt Attempt) error {
	_, err := q.Exec(ctx, `
		INSERT INTO daily_attempt (daily_challenge_id, player_id, attempts_used, solved, clip_length_ms, guess_pattern, guesses, hints, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::text[], $8::text[], $9)
		ON CONFLICT (daily_challenge_id, player_id) DO UPDATE SET
			attempts_used = EXCLUDED.attempts_used,
			solved = EXCLUDED.solved,
			clip_length_ms = EXCLUDED.clip_length_ms,
			guess_pattern = EXCLUDED.guess_pattern,
			guesses = EXCLUDED.guesses,
			hints = EXCLUDED.hints,
			completed_at = EXCLUDED.completed_at`,
		attempt.ChallengeID, attempt.PlayerID, attempt.Step, attempt.Solved, attempt.ClipLengthMS,
		attempt.Pattern, attempt.Guesses, attempt.Hints, attempt.CompletedAt)
	if err != nil {
		return fmt.Errorf("save daily attempt: %w", err)
	}
	return nil
}

func (f BoardFilter) attempts() *Clauses {
	c := &Clauses{parts: []string{"da.completed_at IS NOT NULL"}}
	if f.Since != "" {
		c.Add("dc.challenge_date >= date_trunc($%d, now())::date", f.Since)
	}
	if len(f.PoolIDs) > 0 {
		c.Add("dc.pool_id = ANY($%d::uuid[])", f.PoolIDs)
	}
	c.attemptOutcome(f)
	if f.FriendsOf != "" {
		c.friendsOf("da.player_id", f.FriendsOf)
	}
	return c
}

func (c *Clauses) attemptOutcome(f BoardFilter) {
	if f.HintKinds != nil {
		c.Add("da.hints = $%d::text[]", f.HintKinds)
	}
	if f.WithinMS > 0 {
		c.Add("da.solved AND da.clip_length_ms <= $%d", f.WithinMS)
	}
}

func dailyPoints(steps string) string {
	return "CASE WHEN da.solved THEN greatest(" + steps + " - da.attempts_used - cardinality(da.hints), 1) ELSE 0 END"
}

func DailyBoard(ctx context.Context, q Queryer, f BoardFilter, ladderSteps, limit, offset int) ([]DailyEntry, error) {
	c := f.attempts()
	points := dailyPoints(c.Bind(ladderSteps))
	search := "true"
	if f.Search != "" {
		search = fmt.Sprintf("p.display_name ILIKE $%d", c.Next())
		c.args = append(c.args, LikePattern(f.Search))
	}
	query := fmt.Sprintf(`
		WITH scored AS (
			SELECT da.player_id,
			       sum(%s) AS points,
			       count(*) AS played,
			       count(*) FILTER (WHERE da.solved) AS solved,
			       coalesce(sum(cardinality(da.hints)), 0) AS hints,
			       min(da.clip_length_ms) FILTER (WHERE da.solved) AS fastest_ms,
			       min(da.completed_at) FILTER (WHERE da.solved) AS first_solved
			FROM daily_attempt da
			JOIN daily_challenge dc ON dc.id = da.daily_challenge_id
			JOIN player p ON p.id = da.player_id AND NOT p.is_guest
			WHERE %s
			GROUP BY da.player_id
		), placed AS (
			SELECT s.*, rank() OVER (ORDER BY s.points DESC, s.hints) AS place FROM scored s
		)
		SELECT p.display_name, coalesce(p.colour, ''), coalesce(a.checksum, ''), c.player_id,
		       c.points, c.played, c.solved, c.hints, coalesce(c.fastest_ms, 0), c.place, c.first_solved
		FROM placed c
		JOIN player p ON p.id = c.player_id
		LEFT JOIN asset a ON a.id = p.avatar_asset_id
		WHERE %s
		ORDER BY c.place, c.first_solved, p.display_name
		LIMIT $%d OFFSET $%d`, points, c.Where(), search, c.Next(), c.Next()+1)
	rows, err := q.Query(ctx, query, append(c.args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("daily board: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DailyEntry, error) {
		var entry DailyEntry
		err := row.Scan(&entry.Name, &entry.Colour, &entry.Avatar, &entry.PlayerID,
			&entry.Points, &entry.Played, &entry.Solved, &entry.Hints, &entry.FastestMS, &entry.Place, &entry.SolvedAt)
		return entry, err
	})
	if entries == nil {
		entries = []DailyEntry{}
	}
	return entries, err
}

func DailyHistory(ctx context.Context, q Queryer, playerID string, f BoardFilter, ladderSteps, limit, offset int) ([]DailyHistoryEntry, error) {
	c := &Clauses{parts: []string{"dc.challenge_date < (now() AT TIME ZONE 'utc')::date"}}
	me := c.Bind(playerID)
	points := dailyPoints(c.Bind(ladderSteps))
	if f.Since != "" {
		c.Add("dc.challenge_date >= date_trunc($%d, now())::date", f.Since)
	}
	if len(f.PoolIDs) > 0 {
		c.Add("dc.pool_id = ANY($%d::uuid[])", f.PoolIDs)
	}
	c.attemptOutcome(f)
	if f.Search != "" {
		like := c.Bind(LikePattern(f.Search))
		c.parts = append(c.parts, fmt.Sprintf("(s.title ILIKE %s OR s.subtitle ILIKE %s OR ar.name ILIKE %s)", like, like, like))
	}
	query := fmt.Sprintf(`
		SELECT dc.challenge_date, dc.pool_id, po.name, dc.song_id, s.title, coalesce(s.subtitle, ''),
		       coalesce(ar.name, ''), coalesce(cover.source_url, ''),
		       da.player_id IS NOT NULL, coalesce(da.solved, false),
		       coalesce(da.clip_length_ms, 0), coalesce(da.guess_pattern, ''),
		       coalesce(cardinality(da.hints), 0), %s
		FROM daily_challenge dc
		JOIN pool po ON po.id = dc.pool_id
		JOIN song s ON s.id = dc.song_id
		LEFT JOIN artist ar ON ar.id = s.artist_id
		LEFT JOIN asset cover ON cover.id = s.cover_asset_id
		LEFT JOIN daily_attempt da ON da.daily_challenge_id = dc.id AND da.player_id = %s
		WHERE %s
		ORDER BY dc.challenge_date DESC, po.name
		LIMIT $%d OFFSET $%d`, points, me, c.Where(), c.Next(), c.Next()+1)
	rows, err := q.Query(ctx, query, append(c.args, limit, offset)...)
	if err != nil {
		return nil, fmt.Errorf("daily history: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DailyHistoryEntry, error) {
		var entry DailyHistoryEntry
		var on time.Time
		err := row.Scan(&on, &entry.PoolID, &entry.PoolName, &entry.SongID, &entry.Title, &entry.Subtitle,
			&entry.Artist, &entry.CoverURL, &entry.Played, &entry.Solved,
			&entry.ClipLengthMS, &entry.Pattern, &entry.Hints, &entry.Points)
		entry.Date = on.Format(time.DateOnly)
		return entry, err
	})
	if entries == nil {
		entries = []DailyHistoryEntry{}
	}
	return entries, err
}
