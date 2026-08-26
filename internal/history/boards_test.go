package history

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func TestPointsBoardRanksAccountsOnly(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, _ := playRecordedGame(t, pool, made, 1000)
	ctx := context.Background()

	board, err := db.PointsBoard(ctx, pool, db.BoardFilter{Since: "day"}, "points", 50, 0)
	if err != nil {
		t.Fatalf("PointsBoard: %v", err)
	}
	if len(board) != 1 {
		t.Fatalf("board has %d rows, want only the member (guests never rank)", len(board))
	}
	row := board[0]
	if row.PlayerID != member.ID || row.Place != 1 || row.Rounds != 2 || row.Solved != 2 || row.Games != 1 {
		t.Errorf("row = %+v, want member in first place with 2 solved rounds in 1 game", row)
	}
	if row.Points <= 0 {
		t.Errorf("points = %d, want something earned", row.Points)
	}
}

func TestBoardsFollowTheFilters(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	playRecordedGame(t, pool, made, 1000)
	ctx := context.Background()

	cases := map[string]struct {
		filter db.BoardFilter
		want   int
	}{
		"matching pool":        {db.BoardFilter{PoolIDs: []string{made.poolID}}, 1},
		"other pool":           {db.BoardFilter{PoolIDs: []string{db.NewID()}}, 0},
		"played mode":          {db.BoardFilter{Settings: json.RawMessage(`{"mode":"race"}`)}, 1},
		"other mode":           {db.BoardFilter{Settings: json.RawMessage(`{"mode":"bolt"}`)}, 0},
		"played clip length":   {db.BoardFilter{Settings: json.RawMessage(`{"clip_length_ms":1000}`)}, 1},
		"hint that was used":   {db.BoardFilter{HintKinds: []string{"bpm"}}, 1},
		"no hints":             {db.BoardFilter{HintKinds: []string{}}, 0},
		"hint that was unused": {db.BoardFilter{HintKinds: []string{"bpm", "cover"}}, 0},
		"played song":          {db.BoardFilter{SongID: made.songIDs[0]}, 1},
		"name search":          {db.BoardFilter{Search: "mem"}, 1},
		"missing name":         {db.BoardFilter{Search: "zzz"}, 0},
	}
	for name, tc := range cases {
		points, err := db.PointsBoard(ctx, pool, tc.filter, "", 50, 0)
		if err != nil {
			t.Fatalf("%s: PointsBoard: %v", name, err)
		}
		fastest, err := db.FastestBoard(ctx, pool, tc.filter, 50, 0)
		if err != nil {
			t.Fatalf("%s: FastestBoard: %v", name, err)
		}
		if len(points) != tc.want || len(fastest) != tc.want {
			t.Errorf("%s: points=%d fastest=%d rows, want %d", name, len(points), len(fastest), tc.want)
		}
	}
}

func TestFastestBoardCarriesTheSongAndSearchesByTitle(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, _ := playRecordedGame(t, pool, made, 1000)
	ctx := context.Background()

	board, err := db.FastestBoard(ctx, pool, db.BoardFilter{Search: "song"}, 50, 0)
	if err != nil {
		t.Fatalf("FastestBoard: %v", err)
	}
	if len(board) != 1 {
		t.Fatalf("board has %d rows, want the member's single best solve", len(board))
	}
	row := board[0]
	if row.PlayerID != member.ID || row.SolvedMS <= 0 || row.Title == "" || row.Artist != "Camellia" {
		t.Errorf("row = %+v, want the member's solve with its song attached", row)
	}
}

func TestProfileStatsFollowTheSameFilters(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	_, member, guest := playRecordedGame(t, pool, made, 1000)
	ctx := context.Background()

	profile, err := db.PlayerProfile(ctx, pool, member.ID, db.BoardFilter{})
	if err != nil {
		t.Fatalf("PlayerProfile: %v", err)
	}
	stats := profile.Stats
	if profile.Name != "Member" || stats.Games != 1 || stats.Rounds != 2 || stats.Solved != 2 || stats.HintsAsked != 2 {
		t.Errorf("profile = %+v, want 1 game, 2 rounds, 2 solved, 2 hints asked", profile)
	}
	if stats.Fastest == nil || stats.Fastest.Title == "" || stats.MeanSolvedMS <= 0 {
		t.Errorf("stats = %+v, want a fastest solve with a song and a mean time", stats)
	}

	empty, err := db.PlayerProfile(ctx, pool, member.ID, db.BoardFilter{HintKinds: []string{}})
	if err != nil {
		t.Fatalf("PlayerProfile filtered: %v", err)
	}
	if empty.Stats.Rounds != 0 || empty.Stats.Fastest != nil {
		t.Errorf("filtered stats = %+v, want nothing because every round used a hint", empty.Stats)
	}

	if _, err := db.PlayerProfile(ctx, pool, guest.ID, db.BoardFilter{}); !errors.Is(err, db.ErrNoProfile) {
		t.Errorf("guest profile error = %v, want ErrNoProfile", err)
	}
}

func TestGameKeepsItsOwnSettings(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 2)
	playRecordedGame(t, pool, made, 1000)

	if got := count(t, pool, `SELECT count(*) FROM game WHERE settings->>'mode' = 'race' AND (settings->>'clip_length_ms')::int = 1000`); got != 1 {
		t.Errorf("%d games carry the settings they were played with, want 1", got)
	}
}

func TestHintsCountOnlyUpToEachSolve(t *testing.T) {
	pool := testPool(t)
	made := seedCatalogue(t, pool, 1)

	recorder := NewRecorder(pool, quiet())
	gameID := db.NewID()
	roundID := db.NewID()
	early := lobby.Player{ID: db.NewID(), Name: "Early"}
	late := lobby.Player{ID: db.NewID(), Name: "Late"}
	started := time.Now().Add(-time.Minute)

	recorder.GameStarted(lobby.GameRecord{
		LobbyID: db.NewID(), LobbyCode: "HT45", HostID: early.ID, GameID: gameID,
		Mode: lobby.Race, ConfigHash: "hash", PoolIDs: []string{made.poolID},
		Players: []lobby.Player{early, late},
		Settings: lobby.Settings{
			Mode: lobby.Race, GuessTimeMS: 30000, ClipLengthMS: 5000,
			PointsToWin: 1000, MaxRounds: 1, HintsEnabled: true, PoolIDs: []string{made.poolID},
		},
		SmallestPool: db.MinPoolSongs,
		StartedAt:    started,
	})
	recorder.RoundFinished(lobby.RoundRecord{
		GameID: gameID, RoundID: roundID, SongID: made.songIDs[0], PoolID: made.poolID,
		Ordinal: 1, ClipOffset: time.Second, ClipLength: 5 * time.Second,
		PreparedAt: started, StartedAt: started, EndedAt: started.Add(25 * time.Second), Outcome: "solved",
		Results: []lobby.ResultRecord{
			{PlayerID: early.ID, Correct: true, Solved: 4 * time.Second, Points: 90, Placement: 1},
			{PlayerID: late.ID, Correct: true, Solved: 20 * time.Second, Points: 40, Placement: 2},
		},
		Hints: []lobby.HintRecord{{Kind: "mapper", PlayerID: late.ID, RevealedAt: started.Add(10 * time.Second)}},
	})
	recorder.Stop()

	ctx := context.Background()
	cases := map[string]struct {
		filter db.BoardFilter
		want   lobby.Player
	}{
		"no hints":        {db.BoardFilter{HintKinds: []string{}}, early},
		"mapper revealed": {db.BoardFilter{HintKinds: []string{"mapper"}}, late},
	}
	for name, tc := range cases {
		board, err := db.PointsBoard(ctx, pool, tc.filter, "", 50, 0)
		if err != nil {
			t.Fatalf("%s: PointsBoard: %v", name, err)
		}
		if len(board) != 1 || board[0].PlayerID != tc.want.ID {
			t.Errorf("%s: board = %+v, want only %s", name, board, tc.want.Name)
		}
	}

	profile, err := db.PlayerProfile(ctx, pool, late.ID, db.BoardFilter{})
	if err != nil {
		t.Fatalf("PlayerProfile: %v", err)
	}
	if profile.Stats.HintsAsked != 1 {
		t.Errorf("hints asked = %d, want the one late revealed before solving", profile.Stats.HintsAsked)
	}
}
