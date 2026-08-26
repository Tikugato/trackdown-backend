package history

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func writePlayers(ctx context.Context, tx pgx.Tx, players []lobby.Player) error {
	rows := make([]db.PlayerRow, 0, len(players))
	for _, who := range players {
		rows = append(rows, db.PlayerRow{ID: who.ID, Name: who.Name, Colour: who.Colour, IsGuest: who.IsGuest})
	}
	if err := db.UpsertPlayers(ctx, tx, rows); err != nil {
		return fail("write players", err)
	}
	return nil
}

func writeLobby(ctx context.Context, tx pgx.Tx, record lobby.GameRecord) error {
	settings, err := json.Marshal(record.Settings)
	if err != nil {
		return fail("encode lobby settings", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO lobby (id, code, host_player_id, settings, status)
		VALUES ($1, $2, $3, $4::jsonb, 'playing')
		ON CONFLICT (id) DO UPDATE SET
			status = 'playing',
			host_player_id = EXCLUDED.host_player_id,
			settings = EXCLUDED.settings`,
		record.LobbyID, record.LobbyCode, record.HostID, string(settings))
	if err != nil {
		return fail("write lobby", err)
	}
	if err := writeLobbyPools(ctx, tx, record); err != nil {
		return err
	}
	return writeMemberships(ctx, tx, record)
}

func openLobby(ctx context.Context, tx pgx.Tx, record lobby.LobbyRecord) error {
	settings, err := json.Marshal(record.Settings)
	if err != nil {
		return fail("encode lobby settings", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO lobby (id, code, host_player_id, settings, status)
		VALUES ($1, $2, $3, $4::jsonb, 'open')
		ON CONFLICT (id) DO UPDATE SET settings = EXCLUDED.settings`,
		record.LobbyID, record.Code, record.Host.ID, string(settings))
	if err != nil {
		return fail("open lobby", err)
	}
	return nil
}

func writeLobbyEvent(ctx context.Context, tx pgx.Tx, record lobby.LobbyEventRecord) error {
	detail, err := json.Marshal(record.Detail)
	if err != nil {
		return fail("encode lobby event detail", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO lobby_event (id, lobby_id, player_id, kind, detail)
		VALUES ($1, $2, $3, $4, $5::jsonb)`,
		db.NewID(), record.LobbyID, record.PlayerID, record.Kind, string(detail))
	if err != nil {
		return fail("write lobby event", err)
	}
	return nil
}

func writeLobbyPools(ctx context.Context, tx pgx.Tx, record lobby.GameRecord) error {
	if len(record.PoolIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO lobby_pool (lobby_id, pool_id)
		SELECT $1, unnest($2::uuid[]) ON CONFLICT DO NOTHING`, record.LobbyID, record.PoolIDs)
	if err != nil {
		return fail("write lobby pools", err)
	}
	return nil
}

func writeMemberships(ctx context.Context, tx pgx.Tx, record lobby.GameRecord) error {
	ids := make([]string, 0, len(record.Players))
	players := make([]string, 0, len(record.Players))
	for _, who := range record.Players {
		ids = append(ids, db.NewID())
		players = append(players, who.ID)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO lobby_membership (id, lobby_id, player_id)
		SELECT unnest($1::uuid[]), $2, unnest($3::uuid[])`, ids, record.LobbyID, players)
	if err != nil {
		return fail("write memberships", err)
	}
	return nil
}

func writeGame(ctx context.Context, tx pgx.Tx, record lobby.GameRecord) error {
	settings, err := json.Marshal(record.Settings)
	if err != nil {
		return fail("encode game settings", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO game (id, lobby_id, config_hash, seed, player_count, smallest_pool, started_at, settings)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)
		ON CONFLICT (id) DO NOTHING`,
		record.GameID, record.LobbyID, record.ConfigHash, record.Seed, len(record.Players), record.SmallestPool, record.StartedAt, string(settings))
	if err != nil {
		return fail("write game", err)
	}
	return nil
}

func writeRound(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO round (id, game_id, song_id, pool_id, ordinal, clip_offset_ms, clip_length_ms,
		                   outcome, prepared_at, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (id) DO NOTHING`,
		record.RoundID, record.GameID, record.SongID, record.PoolID, record.Ordinal,
		record.ClipOffset.Milliseconds(), record.ClipLength.Milliseconds(),
		record.Outcome, record.PreparedAt, record.StartedAt, record.EndedAt)
	if err != nil {
		return fail("write round", err)
	}
	return nil
}

func writeResults(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	if len(record.Results) == 0 {
		return nil
	}
	players := make([]string, 0, len(record.Results))
	correct := make([]bool, 0, len(record.Results))
	solved := make([]*int32, 0, len(record.Results))
	wrong := make([]int16, 0, len(record.Results))
	near := make([]int16, 0, len(record.Results))
	points := make([]int32, 0, len(record.Results))
	placement := make([]*int16, 0, len(record.Results))
	speed := make([]float64, 0, len(record.Results))

	for _, result := range record.Results {
		players = append(players, result.PlayerID)
		correct = append(correct, result.Correct)
		solved = append(solved, optionalMillis(result.Correct, result.Solved))
		wrong = append(wrong, int16(result.WrongGuesses))
		near = append(near, int16(result.NearMisses))
		points = append(points, int32(result.Points))
		placement = append(placement, optionalPlace(result.Correct, result.Placement))
		speed = append(speed, result.Speed)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO round_result (round_id, player_id, correct, solved_ms, wrong_guesses, near_misses, points, placement, speed)
		SELECT $1, unnest($2::uuid[]), unnest($3::bool[]), unnest($4::int[]), unnest($5::smallint[]),
		       unnest($6::smallint[]), unnest($7::int[]), unnest($8::smallint[]), unnest($9::numeric[])
		ON CONFLICT (round_id, player_id) DO NOTHING`,
		record.RoundID, players, correct, solved, wrong, near, points, placement, speed)
	if err != nil {
		return fail("write round results", err)
	}
	return nil
}

func writeGuesses(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	if len(record.Guesses) == 0 {
		return nil
	}
	lobbyID, err := lobbyOf(ctx, tx, record.GameID)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(record.Guesses))
	players := make([]string, 0, len(record.Guesses))
	bodies := make([]string, 0, len(record.Guesses))
	counts := make([]int16, 0, len(record.Guesses))
	correct := make([]bool, 0, len(record.Guesses))
	near := make([]bool, 0, len(record.Guesses))
	elapsed := make([]int32, 0, len(record.Guesses))
	sent := make([]time.Time, 0, len(record.Guesses))

	for _, guess := range record.Guesses {
		ids = append(ids, db.NewID())
		players = append(players, guess.PlayerID)
		bodies = append(bodies, guess.Text)
		counts = append(counts, int16(guess.CharCount))
		correct = append(correct, guess.Correct)
		near = append(near, guess.NearMiss)
		elapsed = append(elapsed, int32(guess.Elapsed.Milliseconds()))
		sent = append(sent, guess.SentAt)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO message (id, lobby_id, round_id, player_id, kind, body, char_count, correct, near_miss, elapsed_ms, sent_at)
		SELECT unnest($1::uuid[]), $2, $3, unnest($4::uuid[]), 'guess', unnest($5::text[]),
		       unnest($6::smallint[]), unnest($7::bool[]), unnest($8::bool[]), unnest($9::int[]), unnest($10::timestamptz[])`,
		ids, lobbyID, record.RoundID, players, bodies, counts, correct, near, elapsed, sent)
	if err != nil {
		return fail("write guesses", err)
	}
	return nil
}

func writeChat(ctx context.Context, tx pgx.Tx, record lobby.LobbyChatRecord) error {
	if len(record.Messages) == 0 {
		return nil
	}
	ids := make([]string, 0, len(record.Messages))
	players := make([]string, 0, len(record.Messages))
	bodies := make([]string, 0, len(record.Messages))
	counts := make([]int16, 0, len(record.Messages))
	sent := make([]time.Time, 0, len(record.Messages))
	for _, message := range record.Messages {
		ids = append(ids, db.NewID())
		players = append(players, message.PlayerID)
		bodies = append(bodies, message.Text)
		counts = append(counts, int16(utf8.RuneCountInString(message.Text)))
		sent = append(sent, message.SentAt)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO message (id, lobby_id, player_id, kind, body, char_count, sent_at)
		SELECT unnest($1::uuid[]), $2, unnest($3::uuid[]), 'chat', unnest($4::text[]), unnest($5::smallint[]), unnest($6::timestamptz[])`,
		ids, record.LobbyID, players, bodies, counts, sent)
	if err != nil {
		return fail("write chat", err)
	}
	return nil
}

func writeHints(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	if len(record.Hints) == 0 {
		return nil
	}
	ids := make([]string, 0, len(record.Hints))
	kinds := make([]string, 0, len(record.Hints))
	players := make([]string, 0, len(record.Hints))
	moments := make([]time.Time, 0, len(record.Hints))
	for _, hint := range record.Hints {
		ids = append(ids, db.NewID())
		kinds = append(kinds, hint.Kind)
		players = append(players, hint.PlayerID)
		moments = append(moments, hint.RevealedAt)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO round_hint (id, round_id, kind, triggered_by_player_id, revealed_at)
		SELECT unnest($1::uuid[]), $2, unnest($3::text[]), unnest($4::uuid[]), unnest($5::timestamptz[])
		ON CONFLICT (round_id, kind) DO NOTHING`,
		ids, record.RoundID, kinds, players, moments)
	if err != nil {
		return fail("write hints", err)
	}
	return nil
}

func writeSkips(ctx context.Context, tx pgx.Tx, record lobby.RoundRecord) error {
	var voters []string
	for _, result := range record.Results {
		if result.SkipVoted {
			voters = append(voters, result.PlayerID)
		}
	}
	if len(voters) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO round_skip_vote (round_id, player_id)
		SELECT $1, unnest($2::uuid[]) ON CONFLICT DO NOTHING`, record.RoundID, voters)
	if err != nil {
		return fail("write skip votes", err)
	}
	return nil
}

func lobbyOf(ctx context.Context, tx pgx.Tx, gameID string) (string, error) {
	var id string
	if err := tx.QueryRow(ctx, `SELECT lobby_id FROM game WHERE id = $1`, gameID).Scan(&id); err != nil {
		return "", fail("find lobby for game", err)
	}
	return id, nil
}

func optionalMillis(correct bool, value time.Duration) *int32 {
	if !correct {
		return nil
	}
	millis := int32(value.Milliseconds())
	return &millis
}

func optionalPlace(correct bool, place int) *int16 {
	if !correct || place <= 0 {
		return nil
	}
	small := int16(place)
	return &small
}
