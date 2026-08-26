package history

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func rollUpSong(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	solved := 0
	guesses := len(record.Guesses)
	var speed float64
	fastest := 0
	for _, result := range record.Results {
		if !result.Correct {
			continue
		}
		solved++
		speed += result.Speed
		millis := int(result.Solved.Milliseconds())
		if fastest == 0 || millis < fastest {
			fastest = millis
		}
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO song_stat (song_id, rounds_played, rounds_solved, total_guesses, sum_speed,
		                       fastest_solve_ms, hints_used, last_played_at)
		SELECT $1::uuid, 1, $2::int, $3::int, $4::numeric, nullif($5::int, 0), $6::int, now()
		WHERE EXISTS (SELECT 1 FROM game g WHERE g.id = $7 AND g.smallest_pool >= $8)
		ON CONFLICT (song_id) DO UPDATE SET
			rounds_played = song_stat.rounds_played + 1,
			rounds_solved = song_stat.rounds_solved + EXCLUDED.rounds_solved,
			total_guesses = song_stat.total_guesses + EXCLUDED.total_guesses,
			sum_speed = song_stat.sum_speed + EXCLUDED.sum_speed,
			fastest_solve_ms = least(coalesce(song_stat.fastest_solve_ms, EXCLUDED.fastest_solve_ms), EXCLUDED.fastest_solve_ms),
			hints_used = song_stat.hints_used + EXCLUDED.hints_used,
			last_played_at = now()`,
		record.SongID, solved, guesses, speed, fastest, len(record.Hints), record.GameID, db.MinPoolSongs)
	if err != nil {
		return fail("roll up song stats", err)
	}
	return nil
}

func closeGame(ctx context.Context, tx pgx.Tx, summary lobby.GameSummary) error {
	_, err := tx.Exec(ctx, `
		UPDATE game SET ended_at = $2, round_count = $3, player_count = $4
		WHERE id = $1`,
		summary.GameID, summary.EndedAt, summary.RoundCount, summary.PlayerCount)
	if err != nil {
		return fail("close game", err)
	}
	_, err = tx.Exec(ctx, `
		UPDATE lobby SET status = 'open' WHERE id = (SELECT lobby_id FROM game WHERE id = $1)`, summary.GameID)
	if err != nil {
		return fail("reopen lobby", err)
	}
	return nil
}

func writeGamePlayers(ctx context.Context, tx pgx.Tx, summary lobby.GameSummary) error {
	if len(summary.Standings) == 0 {
		return nil
	}
	players := make([]string, 0, len(summary.Standings))
	scores := make([]int32, 0, len(summary.Standings))
	places := make([]int32, 0, len(summary.Standings))
	for _, standing := range summary.Standings {
		players = append(players, standing.PlayerID)
		scores = append(scores, int32(standing.Score))
		places = append(places, int32(standing.Place))
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO game_player (game_id, player_id, final_score, placement, completed)
		SELECT $1, unnest($2::uuid[]), unnest($3::int[]), unnest($4::int[]), true
		ON CONFLICT (game_id, player_id) DO UPDATE SET
			final_score = EXCLUDED.final_score,
			placement = EXCLUDED.placement,
			completed = true`,
		summary.GameID, players, scores, places)
	if err != nil {
		return fail("write game players", err)
	}
	return nil
}

func rollUpPlayers(ctx context.Context, tx pgx.Tx, summary lobby.GameSummary) error {
	_, err := tx.Exec(ctx, `
		WITH ordered AS (
			SELECT rr.player_id, r.ordinal, rr.correct,
			       row_number() OVER (PARTITION BY rr.player_id ORDER BY r.ordinal DESC) AS position
			FROM round_result rr JOIN round r ON r.id = rr.round_id
			WHERE r.game_id = $1
		),
		first_miss AS (
			SELECT player_id, min(position) AS position FROM ordered WHERE NOT correct GROUP BY player_id
		),
		streaks AS (
			SELECT o.player_id,
			       coalesce(min(f.position) - 1, count(*)) AS run
			FROM ordered o LEFT JOIN first_miss f ON f.player_id = o.player_id
			GROUP BY o.player_id
		),
		results AS (
			SELECT rr.player_id,
			       count(*) AS rounds_played,
			       count(*) FILTER (WHERE rr.correct) AS rounds_solved,
			       coalesce(sum(rr.points), 0) AS points,
			       min(rr.solved_ms) AS fastest,
			       count(*) FILTER (WHERE rr.placement = 1) AS first_blood
			FROM round_result rr JOIN round r ON r.id = rr.round_id
			WHERE r.game_id = $1
			GROUP BY rr.player_id
		),
		guesses AS (
			SELECT m.player_id,
			       count(*) AS messages,
			       count(*) FILTER (WHERE m.correct) AS correct,
			       count(*) FILTER (WHERE m.near_miss) AS near,
			       coalesce(sum(m.char_count), 0) AS characters
			FROM message m JOIN round r ON r.id = m.round_id
			WHERE r.game_id = $1
			GROUP BY m.player_id
		),
		hints AS (
			SELECT h.triggered_by_player_id AS player_id, count(*) AS used
			FROM round_hint h JOIN round r ON r.id = h.round_id
			WHERE r.game_id = $1
			GROUP BY h.triggered_by_player_id
		),
		skips AS (
			SELECT v.player_id, count(*) AS votes
			FROM round_skip_vote v JOIN round r ON r.id = v.round_id
			WHERE r.game_id = $1
			GROUP BY v.player_id
		)
		INSERT INTO player_stat (player_id, games_played, rounds_played, rounds_solved, messages_sent,
		                         guesses_made, guesses_correct, guesses_near_miss, characters_typed,
		                         total_points, fastest_solve_ms, hints_triggered, skips_voted,
		                         first_blood_count, current_streak, best_streak, last_played_at)
		SELECT r.player_id, 1, r.rounds_played, r.rounds_solved,
		       coalesce(g.messages, 0), coalesce(g.messages, 0), coalesce(g.correct, 0),
		       coalesce(g.near, 0), coalesce(g.characters, 0),
		       r.points, r.fastest, coalesce(h.used, 0), coalesce(s.votes, 0),
		       r.first_blood, s2.run, s2.run, now()
		FROM results r
		JOIN player p ON p.id = r.player_id AND NOT p.is_guest
		JOIN streaks s2 ON s2.player_id = r.player_id
		LEFT JOIN guesses g ON g.player_id = r.player_id
		LEFT JOIN hints h ON h.player_id = r.player_id
		LEFT JOIN skips s ON s.player_id = r.player_id
		WHERE EXISTS (SELECT 1 FROM game g WHERE g.id = $1 AND g.smallest_pool >= $2)
		ON CONFLICT (player_id) DO UPDATE SET
			games_played = player_stat.games_played + 1,
			rounds_played = player_stat.rounds_played + EXCLUDED.rounds_played,
			rounds_solved = player_stat.rounds_solved + EXCLUDED.rounds_solved,
			messages_sent = player_stat.messages_sent + EXCLUDED.messages_sent,
			guesses_made = player_stat.guesses_made + EXCLUDED.guesses_made,
			guesses_correct = player_stat.guesses_correct + EXCLUDED.guesses_correct,
			guesses_near_miss = player_stat.guesses_near_miss + EXCLUDED.guesses_near_miss,
			characters_typed = player_stat.characters_typed + EXCLUDED.characters_typed,
			total_points = player_stat.total_points + EXCLUDED.total_points,
			fastest_solve_ms = least(coalesce(player_stat.fastest_solve_ms, EXCLUDED.fastest_solve_ms), EXCLUDED.fastest_solve_ms),
			hints_triggered = player_stat.hints_triggered + EXCLUDED.hints_triggered,
			skips_voted = player_stat.skips_voted + EXCLUDED.skips_voted,
			first_blood_count = player_stat.first_blood_count + EXCLUDED.first_blood_count,
			current_streak = EXCLUDED.current_streak,
			best_streak = greatest(player_stat.best_streak, EXCLUDED.current_streak),
			last_played_at = now()`,
		summary.GameID, db.MinPoolSongs)
	if err != nil {
		return fail("roll up player stats", err)
	}
	return nil
}

func rollUpPools(ctx context.Context, tx pgx.Tx, summary lobby.GameSummary) error {
	_, err := tx.Exec(ctx, `
		WITH scored AS (
			SELECT rr.player_id, r.pool_id,
			       count(*) AS rounds,
			       count(*) FILTER (WHERE rr.correct) AS solved,
			       coalesce(avg(
			           CASE WHEN rr.correct AND s.rounds_solved > 0 AND s.sum_speed > 0
			                THEN rr.speed / (s.sum_speed / s.rounds_solved)
			           END), 0) AS normalized
			FROM round_result rr
			JOIN round r ON r.id = rr.round_id
			LEFT JOIN song_stat s ON s.song_id = r.song_id
			WHERE r.game_id = $1
			GROUP BY rr.player_id, r.pool_id
		)
		INSERT INTO player_pool_stat (player_id, pool_id, ranked_rounds, ranked_solved, mean_normalized_speed, rating, last_played_at)
		SELECT c.player_id, c.pool_id, c.rounds, c.solved, c.normalized, c.normalized, now()
		FROM scored c
		JOIN player p ON p.id = c.player_id AND NOT p.is_guest
		WHERE EXISTS (SELECT 1 FROM game g WHERE g.id = $1 AND g.smallest_pool >= $2)
		ON CONFLICT (player_id, pool_id) DO UPDATE SET
			ranked_rounds = player_pool_stat.ranked_rounds + EXCLUDED.ranked_rounds,
			ranked_solved = player_pool_stat.ranked_solved + EXCLUDED.ranked_solved,
			mean_normalized_speed = (player_pool_stat.mean_normalized_speed * player_pool_stat.ranked_rounds
			                         + EXCLUDED.mean_normalized_speed * EXCLUDED.ranked_rounds)
			                        / nullif(player_pool_stat.ranked_rounds + EXCLUDED.ranked_rounds, 0),
			rating = (player_pool_stat.mean_normalized_speed * player_pool_stat.ranked_rounds
			          + EXCLUDED.mean_normalized_speed * EXCLUDED.ranked_rounds)
			         / nullif(player_pool_stat.ranked_rounds + EXCLUDED.ranked_rounds, 0),
			last_played_at = now()`,
		summary.GameID, db.MinPoolSongs)
	if err != nil {
		return fail("roll up pool stats", err)
	}
	return nil
}

func CloseOrphanedLobbies(ctx context.Context, q db.Queryer) (int64, error) {
	tag, err := q.Exec(ctx, `
		UPDATE lobby SET status = 'closed', closed_at = now()
		WHERE status <> 'closed'`)
	if err != nil {
		return 0, fail("close orphaned lobbies", err)
	}
	return tag.RowsAffected(), nil
}

func CloseAbandonedGames(ctx context.Context, q db.Queryer) (int64, error) {
	tag, err := q.Exec(ctx, `
		UPDATE game g SET ended_at = coalesce(
			(SELECT max(r.ended_at) FROM round r WHERE r.game_id = g.id),
			g.started_at)
		WHERE g.ended_at IS NULL`)
	if err != nil {
		return 0, fail("close abandoned games", err)
	}
	return tag.RowsAffected(), nil
}
