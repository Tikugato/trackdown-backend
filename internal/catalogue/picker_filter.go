package catalogue

import (
	"context"
	"fmt"
	"strings"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func eligibleQuery(c *db.Clauses, pools []lobby.PoolPick) string {
	groups := make([]string, 0, len(pools))
	for _, pick := range pools {
		groups = append(groups, "("+strings.Join(poolClause(c, pick), " AND ")+")")
	}
	return `
		WITH eligible AS (
			SELECT ps.song_id, ps.pool_id
			FROM pool_song ps
			JOIN pool p ON p.id = ps.pool_id
			JOIN song s ON s.id = ps.song_id AND s.audio_hash IS NOT NULL
			LEFT JOIN mapper m ON m.id = s.mapper_id
			LEFT JOIN artist a ON a.id = s.artist_id
			WHERE ` + strings.Join(groups, " OR ") + `
		)`
}

func drawQuery(pools []lobby.PoolPick, count int, seed string) (string, []any) {
	c := &db.Clauses{}
	query := eligibleQuery(c, pools) + `, drawn AS (
			SELECT e.song_id AS id, min(e.pool_id::text)::uuid AS pool_id, array_agg(DISTINCT e.pool_id) AS pool_ids, md5(` + c.Bind(seed) + ` || e.song_id::text) AS lot
			FROM eligible e
			WHERE EXISTS (SELECT 1 FROM song_alias al WHERE al.song_id = e.song_id)
			GROUP BY e.song_id
			ORDER BY lot
			LIMIT ` + c.Bind(count) + `
		)` + playableColumns + ` ORDER BY d.lot`
	return query, c.Args()
}

func (p *Picker) Count(ctx context.Context, pools []lobby.PoolPick) (map[string]int, error) {
	counts := make(map[string]int, len(pools))
	if len(pools) == 0 {
		return counts, nil
	}
	c := &db.Clauses{}
	query := eligibleQuery(c, pools) + ` SELECT pool_id, count(DISTINCT song_id) FROM eligible GROUP BY pool_id`
	rows, err := p.pool.Query(ctx, query, c.Args()...)
	if err != nil {
		return nil, fmt.Errorf("count eligible songs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var poolID string
		var matched int
		if err := rows.Scan(&poolID, &matched); err != nil {
			return nil, fmt.Errorf("scan eligible count: %w", err)
		}
		counts[poolID] = matched
	}
	return counts, rows.Err()
}

func (p *Picker) Suggest(ctx context.Context, pools []lobby.PoolPick, query string, limit int) ([]lobby.Suggestion, error) {
	c := &db.Clauses{}
	pattern, needle := c.Bind(db.LikePattern(query)), c.Bind(query)
	rows, err := p.pool.Query(ctx, eligibleQuery(c, pools)+`
		SELECT title, artist
		FROM (
			SELECT s.title, a.name AS artist, 0 AS closeness, position(`+needle+` in al.alias_normalized) AS at
			FROM eligible e
			JOIN song_alias al ON al.song_id = e.song_id
			JOIN song s ON s.id = e.song_id
			JOIN artist a ON a.id = s.artist_id
			WHERE al.alias_normalized LIKE `+pattern+`
			UNION ALL
			SELECT s.title, a.name, 1, position(`+needle+` in a.name_normalized)
			FROM eligible e
			JOIN song s ON s.id = e.song_id
			JOIN artist a ON a.id = s.artist_id
			WHERE a.name_normalized LIKE `+pattern+`
		) matched
		GROUP BY title, artist
		ORDER BY min(closeness), min(at), title
		LIMIT `+c.Bind(limit), c.Args()...)
	if err != nil {
		return nil, fmt.Errorf("suggest titles: %w", err)
	}
	defer rows.Close()

	suggestions := []lobby.Suggestion{}
	for rows.Next() {
		var found lobby.Suggestion
		if err := rows.Scan(&found.Title, &found.Artist); err != nil {
			return nil, fmt.Errorf("scan suggestion: %w", err)
		}
		suggestions = append(suggestions, found)
	}
	return suggestions, rows.Err()
}

func poolClause(c *db.Clauses, pick lobby.PoolPick) []string {
	filter := pick.Filter
	parts := []string{"ps.pool_id = " + c.Bind(pick.ID)}
	if difficulty := difficultyClause(c, filter); difficulty != "" {
		parts = append(parts, difficulty)
	}
	if ranked := rankedClause(c, filter); ranked != "" {
		parts = append(parts, ranked)
	}
	parts = append(parts, nameClauses(c, "coalesce(m.name_normalized, '')", filter.Mappers)...)
	parts = append(parts, nameClauses(c, "coalesce(a.name_normalized, '')", filter.Artists)...)
	return parts
}

func difficultyClause(c *db.Clauses, filter lobby.PoolFilter) string {
	conditions := []string{"sd.song_id = s.id", "sd.source_id = p.source_id"}
	if filter.RatingMin != nil {
		conditions = append(conditions, "sd.rating >= "+c.Bind(*filter.RatingMin))
	}
	if filter.RatingMax != nil {
		conditions = append(conditions, "sd.rating <= "+c.Bind(*filter.RatingMax))
	}
	if len(filter.Categories) > 0 {
		conditions = append(conditions, "sd.category = ANY("+c.Bind(filter.Categories)+"::text[])")
	}
	if len(conditions) == 2 {
		return ""
	}
	return "EXISTS (SELECT 1 FROM song_difficulty sd WHERE " + strings.Join(conditions, " AND ") + ")"
}

func rankedClause(c *db.Clauses, filter lobby.PoolFilter) string {
	conditions := []string{"ss.song_id = s.id", "ss.source_id = p.source_id", "ss.is_current"}
	if filter.RankedFrom != "" {
		conditions = append(conditions, "ss.ranked_at >= "+c.Bind(filter.RankedFrom)+"::date")
	}
	if filter.RankedTo != "" {
		conditions = append(conditions, "ss.ranked_at < "+c.Bind(filter.RankedTo)+"::date + interval '1 day'")
	}
	if len(conditions) == 3 {
		return ""
	}
	return "EXISTS (SELECT 1 FROM song_source ss WHERE " + strings.Join(conditions, " AND ") + ")"
}

func nameClauses(c *db.Clauses, column string, names lobby.NameFilter) []string {
	var parts []string
	if len(names.Show) > 0 {
		parts = append(parts, column+" LIKE "+quantifier(names.ShowAll)+"("+c.Bind(patterns(names.Show))+"::text[])")
	}
	if len(names.Hide) > 0 {
		parts = append(parts, "NOT ("+column+" LIKE "+quantifier(names.HideAll)+"("+c.Bind(patterns(names.Hide))+"::text[]))")
	}
	return parts
}

func quantifier(all bool) string {
	if all {
		return "ALL"
	}
	return "ANY"
}

func patterns(terms []string) []string {
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		out = append(out, db.LikePattern(term))
	}
	return out
}
