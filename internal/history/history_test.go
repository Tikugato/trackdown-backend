package history

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testPool(t *testing.T) *pgxpool.Pool {
	return dbtest.Pool(t, "history")
}

type seeded struct {
	poolID  string
	songIDs []string
}

func seedCatalogue(t *testing.T, pool *pgxpool.Pool, songs int) seeded {
	t.Helper()
	ctx := context.Background()

	var sourceID string
	if err := pool.QueryRow(ctx, `SELECT id FROM source WHERE kind = 'scoresaber'`).Scan(&sourceID); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	poolID := db.NewID()
	_, err := pool.Exec(ctx, `
		INSERT INTO pool (id, slug, name, kind, source_id) VALUES ($1, 'test-pool', 'Test Pool', 'ranked', $2)`,
		poolID, sourceID)
	if err != nil {
		t.Fatalf("seed pool: %v", err)
	}
	artistID := db.NewID()
	if _, err := pool.Exec(ctx, `INSERT INTO artist (id, name, name_normalized) VALUES ($1, 'Camellia', 'camellia')`, artistID); err != nil {
		t.Fatalf("seed artist: %v", err)
	}

	made := seeded{poolID: poolID}
	for i := range songs {
		songID := db.NewID()
		_, err := pool.Exec(ctx, `
			INSERT INTO song (id, audio_hash, title, artist_id, duration_ms) VALUES ($1, $2, $3, $4, 180000)`,
			songID, fmt.Sprintf("%040x", i+1), fmt.Sprintf("Song %d", i+1), artistID)
		if err != nil {
			t.Fatalf("seed song: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO pool_song (pool_id, song_id) VALUES ($1, $2)`, poolID, songID); err != nil {
			t.Fatalf("seed pool song: %v", err)
		}
		made.songIDs = append(made.songIDs, songID)
	}
	return made
}

type seededPicker struct {
	seeded   seeded
	poolSize int
}

func (p seededPicker) Count(_ context.Context, pools []lobby.PoolPick) (map[string]int, error) {
	counts := make(map[string]int, len(pools))
	for _, pick := range pools {
		counts[pick.ID] = p.poolSize
	}
	return counts, nil
}

func (p seededPicker) Suggest(_ context.Context, _ []lobby.PoolPick, _ string, _ int) ([]lobby.Suggestion, error) {
	return nil, nil
}

func (p seededPicker) Pick(_ context.Context, _ []lobby.PoolPick, count int, _ string) ([]lobby.Track, error) {
	tracks := make([]lobby.Track, 0, count)
	for i := range min(count, len(p.seeded.songIDs)) {
		title := fmt.Sprintf("song %d", i+1)
		tracks = append(tracks, lobby.Track{
			SongID:    p.seeded.songIDs[i],
			PoolID:    p.seeded.poolID,
			AudioHash: fmt.Sprintf("%040x", i+1),
			Duration:  180 * time.Second,
			Objective: lobby.TitleObjective{
				Title:     title,
				Artist:    "Camellia",
				Candidate: matching.Candidate{Aliases: []string{title}},
				Available: []lobby.Hint{{Kind: "bpm", Value: "180"}},
			},
		})
	}
	return tracks, nil
}

func playRecordedGame(t *testing.T, pool *pgxpool.Pool, made seeded, poolSize int) (*Recorder, lobby.Player, lobby.Player) {
	t.Helper()
	ctx := context.Background()

	recorder := NewRecorder(pool, quiet())
	scheduler := lobby.NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := lobby.NewRegistry(scheduler, recorder, quiet())
	t.Cleanup(registry.Shutdown)

	member := lobby.Player{ID: db.NewID(), Name: "Member", IsGuest: false}
	guest := lobby.Player{ID: db.NewID(), Name: "Guest", IsGuest: true}

	room, err := registry.Create(lobby.Config{
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 2000, ClipLengthMS: 1000,
			PointsToWin: 100000, MaxRounds: 2, IntermissionMS: 1, HintsEnabled: true, PoolIDs: []string{made.poolID},
		},
	}, member)
	if err != nil {
		t.Fatalf("create lobby: %v", err)
	}
	if err := room.Join(ctx, guest); err != nil {
		t.Fatalf("join: %v", err)
	}
	events, cancel, err := room.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer cancel()

	if err := room.Start(ctx, member.ID, seededPicker{seeded: made, poolSize: poolSize}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}

	for round := 1; round <= 2; round++ {
		awaitRound(t, events)
		room.Hint(ctx, member.ID, "bpm")
		room.Guess(ctx, member.ID, "totally wrong guess")
		room.Guess(ctx, guest.ID, fmt.Sprintf("sang %d", round))
		time.Sleep(600 * time.Millisecond)
		room.Guess(ctx, member.ID, fmt.Sprintf("song %d", round))
		room.Guess(ctx, guest.ID, fmt.Sprintf("song %d", round))
		awaitEnd(t, events)
	}
	awaitGameEnd(t, events)

	recorder.Stop()
	return recorder, member, guest
}

func awaitRound(t *testing.T, events <-chan lobby.Event) {
	t.Helper()
	waitEvent[lobby.RoundStarted](t, events)
}

func awaitEnd(t *testing.T, events <-chan lobby.Event) {
	t.Helper()
	waitEvent[lobby.RoundEnded](t, events)
}

func awaitGameEnd(t *testing.T, events <-chan lobby.Event) {
	t.Helper()
	waitEvent[lobby.GameEnded](t, events)
}

func waitEvent[T lobby.Event](t *testing.T, events <-chan lobby.Event) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Fatalf("event stream closed waiting for %T", *new(T))
			}
			if _, ok := event.(T); ok {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %T", *new(T))
		}
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var found int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&found); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return found
}

func TestFinishedGameWritesCompleteHistory(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, guest := playRecordedGame(t, pool, made, 1000)

	checks := map[string]struct {
		query string
		want  int
	}{
		"lobby":            {`SELECT count(*) FROM lobby`, 1},
		"lobby_membership": {`SELECT count(*) FROM lobby_membership`, 2},
		"lobby_pool":       {`SELECT count(*) FROM lobby_pool`, 1},
		"game":             {`SELECT count(*) FROM game WHERE ended_at IS NOT NULL`, 1},
		"game_player":      {`SELECT count(*) FROM game_player`, 2},
		"round":            {`SELECT count(*) FROM round WHERE outcome IS NOT NULL`, 2},
		"round_result":     {`SELECT count(*) FROM round_result`, 4},
		"round_hint":       {`SELECT count(*) FROM round_hint`, 2},
		"song_stat":        {`SELECT count(*) FROM song_stat`, 2},
	}
	for name, check := range checks {
		if got := count(t, pool, check.query); got != check.want {
			t.Errorf("%s rows = %d, want %d", name, got, check.want)
		}
	}

	if got := count(t, pool, `SELECT count(*) FROM message`); got < 4 {
		t.Errorf("message rows = %d, want at least one guess per player per round", got)
	}
	if got := count(t, pool, `SELECT round_count FROM game LIMIT 1`); got != 2 {
		t.Errorf("game.round_count = %d, want 2", got)
	}
	if got := count(t, pool, `SELECT count(*) FROM game_player WHERE player_id = $1 AND completed`, guest.ID); got != 1 {
		t.Error("the guest is missing from game_player")
	}
	if got := count(t, pool, `SELECT count(*) FROM round_result WHERE player_id = $1`, member.ID); got != 2 {
		t.Error("the member is missing round results")
	}
}

func TestGuestsAppearPerGameAndInNoAggregate(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, guest := playRecordedGame(t, pool, made, 1000)

	if got := count(t, pool, `SELECT count(*) FROM player WHERE id = $1 AND is_guest`, guest.ID); got != 1 {
		t.Fatal("the guest has no player row")
	}
	if got := count(t, pool, `SELECT count(*) FROM round_result WHERE player_id = $1`, guest.ID); got != 2 {
		t.Error("the guest is missing per-round history")
	}
	if got := count(t, pool, `SELECT count(*) FROM player_stat WHERE player_id = $1`, guest.ID); got != 0 {
		t.Error("a guest reached player_stat, which must never happen")
	}
	if got := count(t, pool, `SELECT count(*) FROM player_pool_stat WHERE player_id = $1`, guest.ID); got != 0 {
		t.Error("a guest reached player_pool_stat, which must never happen")
	}
	if got := count(t, pool, `SELECT count(*) FROM player_stat WHERE player_id = $1`, member.ID); got != 1 {
		t.Error("the registered player is missing from player_stat")
	}
	if got := count(t, pool, `SELECT count(*) FROM player_pool_stat WHERE player_id = $1`, member.ID); got != 1 {
		t.Error("the registered player is missing from player_pool_stat for a rankable pool")
	}
}

func TestAccuracyNumbersReconcileWithTheMessageLog(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, _ := playRecordedGame(t, pool, made, 1000)

	columns := []struct {
		stat    string
		raw     string
		explain string
	}{
		{"guesses_made", `SELECT count(*) FROM message WHERE player_id = $1`, "every guess is a message"},
		{"guesses_correct", `SELECT count(*) FROM message WHERE player_id = $1 AND correct`, "correct guesses"},
		{"guesses_near_miss", `SELECT count(*) FROM message WHERE player_id = $1 AND near_miss`, "near misses"},
		{"characters_typed", `SELECT coalesce(sum(char_count), 0) FROM message WHERE player_id = $1`, "characters typed"},
		{"messages_sent", `SELECT count(*) FROM message WHERE player_id = $1`, "messages sent"},
	}
	for _, column := range columns {
		stat := count(t, pool, `SELECT `+column.stat+` FROM player_stat WHERE player_id = $1`, member.ID)
		raw := count(t, pool, column.raw, member.ID)
		if stat != raw {
			t.Errorf("player_stat.%s = %d but the message log says %d (%s)", column.stat, stat, raw, column.explain)
		}
	}

	solved := count(t, pool, `SELECT rounds_solved FROM player_stat WHERE player_id = $1`, member.ID)
	fromResults := count(t, pool, `SELECT count(*) FROM round_result WHERE player_id = $1 AND correct`, member.ID)
	if solved != fromResults {
		t.Errorf("player_stat.rounds_solved = %d but round_result says %d", solved, fromResults)
	}

	hints := count(t, pool, `SELECT hints_triggered FROM player_stat WHERE player_id = $1`, member.ID)
	if fromHints := count(t, pool, `SELECT count(*) FROM round_hint WHERE triggered_by_player_id = $1`, member.ID); hints != fromHints {
		t.Errorf("player_stat.hints_triggered = %d but round_hint says %d", hints, fromHints)
	}

	if got := count(t, pool, `SELECT rounds_played FROM song_stat LIMIT 1`); got != 1 {
		t.Errorf("song_stat.rounds_played = %d, want 1 per song", got)
	}
}

func TestLobbyChatIsWrittenWithoutARound(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)

	recorder := NewRecorder(pool, quiet())
	lobbyID := db.NewID()
	member := lobby.Player{ID: db.NewID(), Name: "Member"}
	settings := lobby.Settings{Mode: lobby.Race, GuessTimeMS: 30000, ClipLengthMS: 5000, PointsToWin: 10, MaxRounds: 3, PoolIDs: []string{made.poolID}}

	recorder.LobbyOpened(lobby.LobbyRecord{LobbyID: lobbyID, Code: "TALK", Host: member, Settings: settings})
	recorder.LobbyChat(lobby.LobbyChatRecord{LobbyID: lobbyID, Messages: []lobby.ChatRecord{
		{PlayerID: member.ID, Text: "gg", SentAt: time.Now()},
		{PlayerID: member.ID, Text: "réplay?", SentAt: time.Now()},
	}})
	recorder.Stop()

	if got := count(t, pool, `SELECT count(*) FROM message WHERE lobby_id = $1 AND kind = 'chat' AND round_id IS NULL`, lobbyID); got != 2 {
		t.Errorf("%d chat rows persisted, want 2 with no round", got)
	}
	if got := count(t, pool, `SELECT char_count FROM message WHERE lobby_id = $1 AND body = 'réplay?'`, lobbyID); got != 7 {
		t.Errorf("char_count = %d, want 7 runes, not bytes", got)
	}
}

func TestStopFlushesQueuedWritesBeforeReturning(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 3)

	recorder := NewRecorder(pool, quiet())
	gameID := db.NewID()
	member := lobby.Player{ID: db.NewID(), Name: "Member"}

	recorder.GameStarted(lobby.GameRecord{
		LobbyID:    db.NewID(),
		LobbyCode:  "QQ44",
		HostID:     member.ID,
		GameID:     gameID,
		Mode:       lobby.Race,
		ConfigHash: "hash",
		PoolIDs:    []string{made.poolID},
		Players:    []lobby.Player{member},
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 30000, ClipLengthMS: 5000,
			PointsToWin: 10, MaxRounds: 3, PoolIDs: []string{made.poolID},
		},
		StartedAt: time.Now(),
	})
	for ordinal := 1; ordinal <= 3; ordinal++ {
		recorder.RoundFinished(lobby.RoundRecord{
			GameID: gameID, RoundID: db.NewID(), SongID: made.songIDs[ordinal-1], PoolID: made.poolID,
			Ordinal: ordinal, ClipOffset: time.Second, ClipLength: 5 * time.Second,
			PreparedAt: time.Now(), StartedAt: time.Now(), EndedAt: time.Now(), Outcome: "timeout",
			Results: []lobby.ResultRecord{{PlayerID: member.ID}},
		})
	}
	recorder.GameFinished(lobby.GameSummary{
		GameID: gameID, EndedAt: time.Now(), RoundCount: 3, PlayerCount: 1,
		Standings: []lobby.Seat{{PlayerID: member.ID, Place: 1}},
	})

	recorder.Stop()

	if got := recorder.Pending(); got != 0 {
		t.Errorf("%d writes still queued after Stop returned", got)
	}
	if got := count(t, pool, `SELECT count(*) FROM round WHERE game_id = $1`, gameID); got != 3 {
		t.Errorf("%d rounds persisted, want 3, shutdown dropped history", got)
	}
	if got := count(t, pool, `SELECT count(*) FROM game WHERE id = $1 AND ended_at IS NOT NULL`, gameID); got != 1 {
		t.Error("the game was not closed out before shutdown finished")
	}
}

func TestAbandonedGamesAreClosedOnBoot(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)
	ctx := context.Background()

	recorder := NewRecorder(pool, quiet())
	gameID := db.NewID()
	member := lobby.Player{ID: db.NewID(), Name: "Member"}
	recorder.GameStarted(lobby.GameRecord{
		LobbyID: db.NewID(), LobbyCode: "ZZ99", HostID: member.ID, GameID: gameID,
		Mode: lobby.Race, ConfigHash: "hash", PoolIDs: []string{made.poolID},
		Players: []lobby.Player{member},
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 30000, ClipLengthMS: 5000,
			PointsToWin: 10, MaxRounds: 1, PoolIDs: []string{made.poolID},
		},
		StartedAt: time.Now().Add(-time.Hour),
	})
	recorder.Stop()

	if got := count(t, pool, `SELECT count(*) FROM game WHERE ended_at IS NULL`); got != 1 {
		t.Fatalf("%d unfinished games, want the one we abandoned", got)
	}
	closed, err := CloseAbandonedGames(ctx, pool)
	if err != nil {
		t.Fatalf("CloseAbandonedGames: %v", err)
	}
	if closed != 1 {
		t.Errorf("closed %d games, want 1", closed)
	}
	if got := count(t, pool, `SELECT count(*) FROM game WHERE ended_at IS NULL`); got != 0 {
		t.Error("an abandoned game is still open after cleanup")
	}
	if got := count(t, pool, `SELECT count(*) FROM game WHERE ended_at > now() - interval '5 minutes'`); got != 0 {
		t.Error("an abandoned game was stamped with the current time rather than when it actually stopped")
	}
}

func TestNormalizedSpeedSeparatesFastFromSlow(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)
	ctx := context.Background()

	recorder := NewRecorder(pool, quiet())
	scheduler := lobby.NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := lobby.NewRegistry(scheduler, recorder, quiet())
	t.Cleanup(registry.Shutdown)

	quick := lobby.Player{ID: db.NewID(), Name: "Quick"}
	slow := lobby.Player{ID: db.NewID(), Name: "Slow"}

	room, err := registry.Create(lobby.Config{
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 3000, ClipLengthMS: 1000,
			PointsToWin: 100000, MaxRounds: 1, IntermissionMS: 1, HintsEnabled: true, PoolIDs: []string{made.poolID},
		},
	}, quick)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := room.Join(ctx, slow); err != nil {
		t.Fatalf("join: %v", err)
	}
	events, cancel, err := room.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	if err := room.Start(ctx, quick.ID, seededPicker{seeded: made, poolSize: 1000}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitEvent[lobby.RoundStarted](t, events)

	if _, err := room.Guess(ctx, quick.ID, "song 1"); err != nil {
		t.Fatalf("quick guess: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := room.Guess(ctx, slow.ID, "song 1"); err != nil {
		t.Fatalf("slow guess: %v", err)
	}
	waitEvent[lobby.GameEnded](t, events)
	recorder.Stop()

	var quickSpeed, slowSpeed float64
	err = pool.QueryRow(ctx, `SELECT speed FROM round_result WHERE player_id = $1`, quick.ID).Scan(&quickSpeed)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT speed FROM round_result WHERE player_id = $1`, slow.ID).Scan(&slowSpeed); err != nil {
		t.Fatal(err)
	}
	if quickSpeed <= slowSpeed {
		t.Errorf("stored speed: quick %.4f, slow %.4f, want the faster solve higher", quickSpeed, slowSpeed)
	}
	if quickSpeed < 0.40 || quickSpeed > 1.0 {
		t.Errorf("stored speed %.4f is outside the scoring range of 0.40 to 1.00", quickSpeed)
	}

	var quickRating, slowRating float64
	if err := pool.QueryRow(ctx, `SELECT rating FROM player_pool_stat WHERE player_id = $1`, quick.ID).Scan(&quickRating); err != nil {
		t.Fatalf("quick has no pool rating: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT rating FROM player_pool_stat WHERE player_id = $1`, slow.ID).Scan(&slowRating); err != nil {
		t.Fatalf("slow has no pool rating: %v", err)
	}
	if quickRating <= slowRating {
		t.Errorf("pool rating: quick %.4f, slow %.4f, want the faster player rated higher", quickRating, slowRating)
	}
	if quickRating <= 1.0 || slowRating >= 1.0 {
		t.Errorf("ratings %.4f and %.4f should straddle 1.0, since it is speed relative to this song's average",
			quickRating, slowRating)
	}
}

func TestSettingsChangesAreAudited(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)
	ctx := context.Background()

	recorder := NewRecorder(pool, quiet())
	scheduler := lobby.NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := lobby.NewRegistry(scheduler, recorder, quiet())
	t.Cleanup(registry.Shutdown)

	host := lobby.Player{ID: db.NewID(), Name: "Host"}
	settings := lobby.Settings{
		Mode: lobby.Race, GuessTimeMS: 3000, ClipLengthMS: 1000,
		PointsToWin: 100, MaxRounds: 3, IntermissionMS: 1, PoolIDs: []string{made.poolID},
	}
	room, err := registry.Create(lobby.Config{Settings: settings}, host)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	settings.HintsEnabled = false
	settings.MaxRounds = 7
	if err := room.UpdateSettings(ctx, host.ID, settings); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	recorder.Stop()

	if got := count(t, pool, `SELECT count(*) FROM lobby WHERE id = $1`, room.ID()); got != 1 {
		t.Fatal("the lobby row was never written, so nothing can reference it")
	}
	if got := count(t, pool, `SELECT count(*) FROM lobby_event WHERE kind = 'settings_changed'`); got != 1 {
		t.Errorf("%d settings_changed events recorded, want 1", got)
	}

	var rounds int
	err = pool.QueryRow(ctx, `
		SELECT (detail->>'max_rounds')::int FROM lobby_event WHERE kind = 'settings_changed'`).Scan(&rounds)
	if err != nil {
		t.Fatalf("read audit detail: %v", err)
	}
	if rounds != 7 {
		t.Errorf("audit detail says max_rounds %d, want 7", rounds)
	}

	var stored int
	err = pool.QueryRow(ctx, `SELECT (settings->>'max_rounds')::int FROM lobby WHERE id = $1`, room.ID()).Scan(&stored)
	if err != nil {
		t.Fatal(err)
	}
	if stored != 3 {
		t.Errorf("lobby row settings show max_rounds %d, want the value at creation until a game starts", stored)
	}
}

func TestEveryShippedHintKindCanBeRecorded(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)

	recorder := NewRecorder(pool, quiet())
	gameID := db.NewID()
	roundID := db.NewID()
	member := lobby.Player{ID: db.NewID(), Name: "Member"}

	recorder.GameStarted(lobby.GameRecord{
		LobbyID: db.NewID(), LobbyCode: "HT44", HostID: member.ID, GameID: gameID,
		Mode: lobby.Race, ConfigHash: "hash", PoolIDs: []string{made.poolID},
		Players: []lobby.Player{member},
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 30000, ClipLengthMS: 5000,
			PointsToWin: 10, MaxRounds: 1, PoolIDs: []string{made.poolID},
		},
		StartedAt: time.Now(),
	})

	kinds := []string{"duration", "bpm", "ranked_date", "pool", "stars", "mapper", "cover"}
	hints := make([]lobby.HintRecord, 0, len(kinds))
	for _, kind := range kinds {
		hints = append(hints, lobby.HintRecord{Kind: kind, PlayerID: member.ID, RevealedAt: time.Now()})
	}
	recorder.RoundFinished(lobby.RoundRecord{
		GameID: gameID, RoundID: roundID, SongID: made.songIDs[0], PoolID: made.poolID,
		Ordinal: 1, ClipOffset: time.Second, ClipLength: 5 * time.Second,
		PreparedAt: time.Now(), StartedAt: time.Now(), EndedAt: time.Now(), Outcome: "timeout",
		Results: []lobby.ResultRecord{{PlayerID: member.ID}},
		Hints:   hints,
	})
	recorder.Stop()

	if got := count(t, pool, `SELECT count(*) FROM round_hint WHERE round_id = $1`, roundID); got != len(kinds) {
		t.Errorf("%d hints recorded, want all %d shipped kinds, so spending one never loses the round", got, len(kinds))
	}
	if got := count(t, pool, `SELECT count(*) FROM round WHERE id = $1`, roundID); got != 1 {
		t.Error("the round row was lost, which is what a rejected hint kind used to cause")
	}
}

func TestTinyPoolGamesStayOutOfTheStats(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	playRecordedGame(t, pool, made, db.MinPoolSongs-1)

	if got := count(t, pool, `SELECT smallest_pool FROM game LIMIT 1`); got != db.MinPoolSongs-1 {
		t.Errorf("game.smallest_pool = %d, want the smallest picked pool recorded", got)
	}
	if got := count(t, pool, `SELECT count(*) FROM game_player`); got != 2 {
		t.Error("the game itself must still be written")
	}
	for _, table := range []string{"song_stat", "player_stat", "player_pool_stat"} {
		if got := count(t, pool, `SELECT count(*) FROM `+table); got != 0 {
			t.Errorf("%s rows = %d, want none for a game drawn from under %d songs", table, got, db.MinPoolSongs)
		}
	}
	board, err := db.PointsBoard(context.Background(), pool, db.BoardFilter{}, "points", 10, 0)
	if err != nil {
		t.Fatalf("points board: %v", err)
	}
	if len(board) != 0 {
		t.Errorf("points board has %d entries, want none from a tiny pool", len(board))
	}
}
