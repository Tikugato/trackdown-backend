package daily

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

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
	made := seeded{poolID: db.NewID()}
	_, err := pool.Exec(ctx, `
		INSERT INTO pool (id, slug, name, kind, source_id) VALUES ($1, 'daily-pool', 'Daily Pool', 'ranked', $2)`,
		made.poolID, sourceID)
	if err != nil {
		t.Fatalf("seed pool: %v", err)
	}
	for i := range songs {
		songID := db.NewID()
		_, err := pool.Exec(ctx, `INSERT INTO song (id, audio_hash, title, duration_ms) VALUES ($1, $2, $3, 180000)`,
			songID, fmt.Sprintf("%040x", i+1), fmt.Sprintf("Song %d", i+1))
		if err != nil {
			t.Fatalf("seed song: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO pool_song (pool_id, song_id) VALUES ($1, $2)`, made.poolID, songID); err != nil {
			t.Fatalf("seed pool song: %v", err)
		}
		made.songIDs = append(made.songIDs, songID)
	}
	return made
}

type fakeTracks struct {
	seeded  seeded
	ratings int
}

func (f *fakeTracks) trackFor(songID string) lobby.Track {
	title := "song " + songID[len(songID)-8:]
	return lobby.Track{
		SongID:    songID,
		PoolID:    f.seeded.poolID,
		Source:    "scoresaber",
		Rating:    "stars",
		AudioHash: strings.Repeat("a", 40),
		Duration:  180 * time.Second,
		Objective: lobby.TitleObjective{
			Title:     title,
			CoverURL:  "https://cdn.example/cover.png",
			Candidate: matching.Candidate{Aliases: []string{title}},
			Available: []lobby.Hint{{Kind: "bpm", Value: "180"}, {Kind: "cover"}},
		},
	}
}

func (f *fakeTracks) Pick(_ context.Context, _ []lobby.PoolPick, _ int, _ string) ([]lobby.Track, error) {
	return []lobby.Track{f.trackFor(f.seeded.songIDs[0])}, nil
}

func (f *fakeTracks) Track(_ context.Context, _, songID string) (lobby.Track, error) {
	return f.trackFor(songID), nil
}

func (f *fakeTracks) RatingHint(_ context.Context, _ lobby.Track) (lobby.Hint, bool) {
	f.ratings++
	return lobby.Hint{Kind: "stars", Value: "Expert+: 9.10"}, true
}

func newService(t *testing.T) (*Service, seeded, *pgxpool.Pool) {
	t.Helper()
	pool := dbtest.Pool(t, "daily")
	made := seedCatalogue(t, pool, 2)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(pool, &fakeTracks{seeded: made}, nil, log), made, pool
}

func answer(t *testing.T, view View) string {
	t.Helper()
	return view.Challenge.Track.Objective.Reveal().Title
}

func TestDailyIsOnePerPoolPerDayAndSharedBetweenPlayers(t *testing.T) {
	service, made, _ := newService(t)
	ctx := context.Background()
	first := lobby.Player{ID: db.NewID(), Name: "First"}
	second := lobby.Player{ID: db.NewID(), Name: "Second", IsGuest: true}

	a, err := service.State(ctx, first, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	b, err := service.State(ctx, second, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if a.Challenge.ID != b.Challenge.ID || a.Challenge.Track.SongID != made.songIDs[0] {
		t.Errorf("players got different challenges: %s vs %s", a.Challenge.ID, b.Challenge.ID)
	}
	if a.Done() || a.ClipIndex() != 0 || a.ClipLength() != Ladder[0] {
		t.Errorf("a fresh attempt should start on the shortest clip, got %+v", a.Attempt)
	}
	if _, err := service.State(ctx, first, "not-an-id"); err != ErrNoSuchPool {
		t.Errorf("bad pool id gave %v, want ErrNoSuchPool", err)
	}
}

func TestWrongGuessesAndSkipsClimbTheLadderUntilTheAnswerIsRevealed(t *testing.T) {
	service, made, _ := newService(t)
	ctx := context.Background()
	who := lobby.Player{ID: db.NewID(), Name: "Climber"}

	view, err := service.Guess(ctx, who, made.poolID, "nope")
	if err != nil {
		t.Fatalf("Guess: %v", err)
	}
	if view.Verdict != "no_match" || view.Attempt.Step != 1 || view.Attempt.Pattern != "x" || len(view.Attempt.Guesses) != 1 {
		t.Errorf("after a miss = %+v", view.Attempt)
	}
	if view.ClipLength() != Ladder[1] {
		t.Errorf("clip after a miss = %s, want %s", view.ClipLength(), Ladder[1])
	}
	for range len(Ladder) - 2 {
		if view, err = service.Skip(ctx, who, made.poolID); err != nil {
			t.Fatalf("Skip: %v", err)
		}
	}
	if view.Done() || view.Attempt.Step != len(Ladder)-1 {
		t.Fatalf("one step should remain, got %+v", view.Attempt)
	}
	view, err = service.Skip(ctx, who, made.poolID)
	if err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if !view.Done() || view.Attempt.Solved || view.Attempt.Pattern != "x-----" || view.Attempt.ClipLengthMS != 10000 {
		t.Errorf("exhausted attempt = %+v", view.Attempt)
	}
	again, err := service.Guess(ctx, who, made.poolID, answer(t, view))
	if err != nil {
		t.Fatalf("Guess after done: %v", err)
	}
	if again.Attempt.Solved || again.Verdict != "" {
		t.Errorf("a finished attempt accepted a guess: %+v", again.Attempt)
	}
}

func TestSolvingStopsTheLadderAndNearMissesCostNothing(t *testing.T) {
	service, made, _ := newService(t)
	ctx := context.Background()
	who := lobby.Player{ID: db.NewID(), Name: "Solver"}

	view, err := service.Skip(ctx, who, made.poolID)
	if err != nil {
		t.Fatalf("Skip: %v", err)
	}
	title := answer(t, view)
	near, err := service.Guess(ctx, who, made.poolID, title[:len(title)-2]+"qq")
	if err != nil {
		t.Fatalf("Guess: %v", err)
	}
	if near.Verdict != "near_miss" || near.Attempt.Step != 1 || near.Attempt.Pattern != "-" {
		t.Errorf("near miss burned a step: %+v verdict %s", near.Attempt, near.Verdict)
	}
	solved, err := service.Guess(ctx, who, made.poolID, title)
	if err != nil {
		t.Fatalf("Guess: %v", err)
	}
	if !solved.Done() || !solved.Attempt.Solved || solved.Attempt.Pattern != "-o" || solved.Attempt.ClipLengthMS != 500 {
		t.Errorf("solved attempt = %+v", solved.Attempt)
	}
	reloaded, err := service.State(ctx, who, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !reloaded.Done() || reloaded.Attempt.Pattern != "-o" {
		t.Errorf("the attempt did not persist: %+v", reloaded.Attempt)
	}
}

func TestHintsAreRememberedAndOnlyOfferedKindsCount(t *testing.T) {
	service, made, _ := newService(t)
	ctx := context.Background()
	who := lobby.Player{ID: db.NewID(), Name: "Curious"}

	view, err := service.Hint(ctx, who, made.poolID, "mapper")
	if err != nil {
		t.Fatalf("Hint: %v", err)
	}
	if len(view.Attempt.Hints) != 0 {
		t.Errorf("an unoffered hint was recorded: %v", view.Attempt.Hints)
	}
	view, err = service.Hint(ctx, who, made.poolID, "cover")
	if err != nil {
		t.Fatalf("Hint: %v", err)
	}
	view, err = service.Hint(ctx, who, made.poolID, "bpm")
	if err != nil {
		t.Fatalf("Hint: %v", err)
	}
	if strings.Join(view.Attempt.Hints, ",") != "bpm,cover" || len(view.HintValues()) != 2 {
		t.Errorf("hints = %v values = %v", view.Attempt.Hints, view.HintValues())
	}
	media, err := service.MediaFor(ctx, view.Challenge.ID, "0", who.ID)
	if err != nil {
		t.Fatalf("MediaFor: %v", err)
	}
	if !media.CoverRevealed || media.Length != Ladder[0] || media.Offset != view.Challenge.Offset {
		t.Errorf("media = %+v", media)
	}
	if _, err := service.MediaFor(ctx, view.Challenge.ID, "3", who.ID); err == nil {
		t.Error("a clip beyond the reached step was served")
	}
	if _, err := service.MediaFor(ctx, db.NewID(), "0", who.ID); err == nil {
		t.Error("an unknown challenge was served")
	}
}

func TestAFinishedAttemptPlaysTheWholeTrackFromTheClipPoint(t *testing.T) {
	service, made, _ := newService(t)
	ctx := context.Background()
	who := lobby.Player{ID: db.NewID(), Name: "Jammer"}

	var view View
	for range Ladder {
		got, err := service.Skip(ctx, who, made.poolID)
		if err != nil {
			t.Fatalf("Skip: %v", err)
		}
		view = got
	}
	if !view.Done() {
		t.Fatalf("the ladder did not finish: %+v", view.Attempt)
	}
	remainder := view.Challenge.Track.Duration - view.Challenge.Offset
	if view.ClipLength() != remainder {
		t.Errorf("finished clip length = %s, want the remainder %s", view.ClipLength(), remainder)
	}
	media, err := service.MediaFor(ctx, view.Challenge.ID, strconv.Itoa(view.ClipIndex()), who.ID)
	if err != nil {
		t.Fatalf("MediaFor: %v", err)
	}
	if media.Length != remainder || media.Offset != view.Challenge.Offset {
		t.Errorf("finished media = %+v, want the full remainder from the clip point", media)
	}
	if media.Length <= Ladder[len(Ladder)-1] {
		t.Errorf("the finished clip is only %s, no longer than the last ladder step", media.Length)
	}
}

func TestDistributionCountsFinishersPerClipLengthIncludingGuestsAndMisses(t *testing.T) {
	service, made, pool := newService(t)
	ctx := context.Background()

	solveAt := func(name string, skips int, guest bool) {
		who := lobby.Player{ID: db.NewID(), Name: name, IsGuest: guest}
		var view View
		for range skips {
			got, err := service.Skip(ctx, who, made.poolID)
			if err != nil {
				t.Fatalf("Skip: %v", err)
			}
			view = got
		}
		if _, err := service.Guess(ctx, who, made.poolID, answer(t, mustState(t, service, who, made.poolID, view))); err != nil {
			t.Fatalf("Guess: %v", err)
		}
	}
	solveAt("QuickA", 0, false)
	solveAt("QuickB", 0, true)
	solveAt("Mid", 2, false)

	misser := lobby.Player{ID: db.NewID(), Name: "Misser"}
	for range Ladder {
		if _, err := service.Skip(ctx, misser, made.poolID); err != nil {
			t.Fatalf("Skip: %v", err)
		}
	}

	challenge, _, err := db.FindChallenge(ctx, pool, made.poolID, time.Now().UTC().Format(time.DateOnly))
	if err != nil {
		t.Fatalf("FindChallenge: %v", err)
	}
	dist, err := db.DailyDistribution(ctx, pool, challenge.ID)
	if err != nil {
		t.Fatalf("DailyDistribution: %v", err)
	}
	got := map[int]int{}
	for _, bucket := range dist.Solved {
		got[bucket.ClipLengthMS] = bucket.Count
	}
	if got[100] != 2 {
		t.Errorf("solved at 0.1s = %d, want 2 including the guest", got[100])
	}
	if got[1000] != 1 {
		t.Errorf("solved at 1s = %d, want 1", got[1000])
	}
	if dist.Missed != 1 {
		t.Errorf("missed = %d, want 1", dist.Missed)
	}
}

func mustState(t *testing.T, service *Service, who lobby.Player, poolID string, fallback View) View {
	t.Helper()
	if fallback.Challenge.ID != "" {
		return fallback
	}
	view, err := service.State(context.Background(), who, poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	return view
}

func TestDailyBoardTiesPlayersWhoMatchOnPointsAndHints(t *testing.T) {
	service, made, pool := newService(t)
	ctx := context.Background()
	first := lobby.Player{ID: db.NewID(), Name: "First"}
	second := lobby.Player{ID: db.NewID(), Name: "Second"}
	behind := lobby.Player{ID: db.NewID(), Name: "Behind"}

	view, err := service.State(ctx, first, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	title := answer(t, view)
	for _, who := range []lobby.Player{first, second} {
		if _, err := service.Guess(ctx, who, made.poolID, title); err != nil {
			t.Fatalf("Guess: %v", err)
		}
	}
	if _, err := service.Skip(ctx, behind, made.poolID); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if _, err := service.Guess(ctx, behind, made.poolID, title); err != nil {
		t.Fatalf("Guess: %v", err)
	}

	board, err := db.DailyBoard(ctx, pool, db.BoardFilter{Since: "day", PoolIDs: []string{made.poolID}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard: %v", err)
	}
	if len(board) != 3 {
		t.Fatalf("board has %d rows, want 3: %+v", len(board), board)
	}
	if board[0].Place != 1 || board[1].Place != 1 {
		t.Errorf("places = %d and %d, want both 1 because points and hints match", board[0].Place, board[1].Place)
	}
	if board[0].PlayerID != first.ID || board[1].PlayerID != second.ID {
		t.Errorf("tied rows = %s then %s, want the earlier solver listed first", board[0].Name, board[1].Name)
	}
	if board[2].Place != 3 {
		t.Errorf("third place = %d, want 3 so a tie of two skips second", board[2].Place)
	}
	for _, row := range board {
		if row.SolvedAt == nil || row.SolvedAt.IsZero() {
			t.Errorf("%s has no solved_at, the board cannot show how long ago it happened", row.Name)
		}
	}
}

func TestDailyBoardCountsAHintLikeAWrongGuessAndFiltersByFriends(t *testing.T) {
	service, made, pool := newService(t)
	ctx := context.Background()
	quick := lobby.Player{ID: db.NewID(), Name: "Quick"}
	slow := lobby.Player{ID: db.NewID(), Name: "Slow"}
	hinted := lobby.Player{ID: db.NewID(), Name: "Hinted"}
	guest := lobby.Player{ID: db.NewID(), Name: "Guest", IsGuest: true}

	view, err := service.State(ctx, quick, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	title := answer(t, view)
	for _, who := range []lobby.Player{quick, hinted, guest} {
		if who.ID == hinted.ID {
			if _, err := service.Hint(ctx, who, made.poolID, "bpm"); err != nil {
				t.Fatalf("Hint: %v", err)
			}
		}
		if _, err := service.Guess(ctx, who, made.poolID, title); err != nil {
			t.Fatalf("Guess: %v", err)
		}
	}
	if _, err := service.Skip(ctx, slow, made.poolID); err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if _, err := service.Guess(ctx, slow, made.poolID, title); err != nil {
		t.Fatalf("Guess: %v", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO friendship (requester_id, addressee_id, status, answered_at) VALUES ($1, $2, 'accepted', now())`, quick.ID, slow.ID)
	if err != nil {
		t.Fatalf("befriend: %v", err)
	}

	board, err := db.DailyBoard(ctx, pool, db.BoardFilter{Since: "day", PoolIDs: []string{made.poolID}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard: %v", err)
	}
	if len(board) != 3 {
		t.Fatalf("board has %d rows, want 3 (guests never rank): %+v", len(board), board)
	}
	if board[0].PlayerID != quick.ID || board[0].Points != 6 || board[0].FastestMS != 100 {
		t.Errorf("first = %+v, want quick with 6 points at 100ms", board[0])
	}
	if board[1].PlayerID != slow.ID || board[1].Points != 5 || board[1].FastestMS != 500 {
		t.Errorf("second = %+v, want slow with 5 points at 500ms", board[1])
	}
	if board[2].PlayerID != hinted.ID || board[2].Points != 5 || board[2].Hints != 1 || board[2].Place != 3 {
		t.Errorf("third = %+v, want the hinted 100ms solve docked to 5 points and placed behind slow", board[2])
	}

	friends, err := db.DailyBoard(ctx, pool, db.BoardFilter{FriendsOf: quick.ID}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard friends: %v", err)
	}
	if len(friends) != 2 || friends[0].PlayerID != quick.ID || friends[1].PlayerID != slow.ID {
		t.Errorf("friends board = %+v, want quick and slow only", friends)
	}
	within, err := db.DailyBoard(ctx, pool, db.BoardFilter{WithinMS: 100}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard within: %v", err)
	}
	if len(within) != 2 {
		t.Errorf("within 100ms = %+v, want quick and hinted", within)
	}
	noHints, err := db.DailyBoard(ctx, pool, db.BoardFilter{HintKinds: []string{}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard no hints: %v", err)
	}
	if len(noHints) != 2 {
		t.Errorf("no hints = %+v, want quick and slow", noHints)
	}
}

func TestHintsNeverDropASolveBelowOnePoint(t *testing.T) {
	service, made, pool := newService(t)
	ctx := context.Background()
	late := lobby.Player{ID: db.NewID(), Name: "Late"}

	view, err := service.State(ctx, late, made.poolID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	for _, kind := range []string{"bpm", "cover"} {
		if _, err := service.Hint(ctx, late, made.poolID, kind); err != nil {
			t.Fatalf("Hint: %v", err)
		}
	}
	for range len(Ladder) - 1 {
		if _, err := service.Skip(ctx, late, made.poolID); err != nil {
			t.Fatalf("Skip: %v", err)
		}
	}
	if _, err := service.Guess(ctx, late, made.poolID, answer(t, view)); err != nil {
		t.Fatalf("Guess: %v", err)
	}

	board, err := db.DailyBoard(ctx, pool, db.BoardFilter{Since: "day", PoolIDs: []string{made.poolID}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyBoard: %v", err)
	}
	if len(board) != 1 || board[0].Points != 1 {
		t.Errorf("board = %+v, want one row worth 1 point rather than a negative score", board)
	}
}

func pastChallenge(t *testing.T, pool *pgxpool.Pool, made seeded, daysAgo, song int) db.Challenge {
	t.Helper()
	challenge := db.Challenge{
		ID:     db.NewID(),
		PoolID: made.poolID,
		SongID: made.songIDs[song],
		Date:   time.Now().UTC().AddDate(0, 0, -daysAgo).Format(time.DateOnly),
	}
	if err := db.CreateChallenge(context.Background(), pool, challenge); err != nil {
		t.Fatalf("seed past challenge: %v", err)
	}
	return challenge
}

func TestDailyHistoryListsPastDaysIncludingOnesNeverPlayed(t *testing.T) {
	service, made, pool := newService(t)
	ctx := context.Background()
	me := lobby.Player{ID: db.NewID(), Name: "Me"}

	yesterday := pastChallenge(t, pool, made, 1, 0)
	pastChallenge(t, pool, made, 2, 1)
	if err := db.UpsertPlayers(ctx, pool, []db.PlayerRow{{ID: me.ID, Name: me.Name}}); err != nil {
		t.Fatalf("UpsertPlayers: %v", err)
	}
	done := time.Now()
	solved := db.Attempt{
		ChallengeID: yesterday.ID, PlayerID: me.ID, Solved: true, ClipLengthMS: 100,
		Pattern: markSolved, Guesses: []string{}, Hints: []string{"bpm"}, CompletedAt: &done,
	}
	if err := db.SaveAttempt(ctx, pool, solved); err != nil {
		t.Fatalf("SaveAttempt: %v", err)
	}
	if _, err := service.State(ctx, me, made.poolID); err != nil {
		t.Fatalf("State: %v", err)
	}

	history, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("history has %d rows, want the two past days without today: %+v", len(history), history)
	}
	if history[0].Date != yesterday.Date || !history[0].Played || !history[0].Solved {
		t.Errorf("newest row = %+v, want yesterday solved", history[0])
	}
	if history[0].Points != len(Ladder)-1 || history[0].Hints != 1 {
		t.Errorf("newest row scored %d with %d hints, want %d after one hint", history[0].Points, history[0].Hints, len(Ladder)-1)
	}
	if history[1].Played || history[1].Points != 0 {
		t.Errorf("older row = %+v, want an untouched day worth nothing", history[1])
	}
	if history[1].Title == "" || history[1].SongID != made.songIDs[1] {
		t.Errorf("older row = %+v, want the song revealed for a day that is over", history[1])
	}
}

func TestDailyHistoryFiltersByPoolAndPages(t *testing.T) {
	_, made, pool := newService(t)
	ctx := context.Background()
	me := lobby.Player{ID: db.NewID(), Name: "Me"}

	pastChallenge(t, pool, made, 1, 0)
	pastChallenge(t, pool, made, 2, 1)
	if err := db.UpsertPlayers(ctx, pool, []db.PlayerRow{{ID: me.ID, Name: me.Name}}); err != nil {
		t.Fatalf("UpsertPlayers: %v", err)
	}

	page, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{PoolIDs: []string{made.poolID}}, len(Ladder), 1, 1)
	if err != nil {
		t.Fatalf("DailyHistory: %v", err)
	}
	if len(page) != 1 || page[0].PoolID != made.poolID {
		t.Fatalf("second page = %+v, want one row from the asked pool", page)
	}
	elsewhere, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{PoolIDs: []string{db.NewID()}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory other pool: %v", err)
	}
	if len(elsewhere) != 0 {
		t.Errorf("other pool = %+v, want nothing", elsewhere)
	}
}

func TestDailyHistorySearchesTitlesAndArtists(t *testing.T) {
	_, made, pool := newService(t)
	ctx := context.Background()
	me := lobby.Player{ID: db.NewID(), Name: "Me"}

	pastChallenge(t, pool, made, 1, 0)
	pastChallenge(t, pool, made, 2, 1)
	if err := db.UpsertPlayers(ctx, pool, []db.PlayerRow{{ID: me.ID, Name: me.Name}}); err != nil {
		t.Fatalf("UpsertPlayers: %v", err)
	}

	found, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{Search: "song 2"}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory search: %v", err)
	}
	if len(found) != 1 || found[0].SongID != made.songIDs[1] {
		t.Fatalf("search for a title = %+v, want only the second song", found)
	}
	artistID := db.NewID()
	if _, err := pool.Exec(ctx, `INSERT INTO artist (id, name, name_normalized) VALUES ($1, 'Camellia', 'camellia')`, artistID); err != nil {
		t.Fatalf("seed artist: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE song SET artist_id = $1 WHERE id = $2`, artistID, made.songIDs[0]); err != nil {
		t.Fatalf("attach artist: %v", err)
	}
	byArtist, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{Search: "camel"}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory artist search: %v", err)
	}
	if len(byArtist) != 1 || byArtist[0].SongID != made.songIDs[0] || byArtist[0].Artist != "Camellia" {
		t.Errorf("search by artist = %+v, want the day whose track is by Camellia", byArtist)
	}
	none, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{Search: "nothing like this"}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory empty search: %v", err)
	}
	if len(none) != 0 {
		t.Errorf("search with no match = %+v, want nothing", none)
	}
}

func TestDailyHistoryNarrowsByClipLengthHintsAndWindow(t *testing.T) {
	_, made, pool := newService(t)
	ctx := context.Background()
	me := lobby.Player{ID: db.NewID(), Name: "Me"}

	quick := pastChallenge(t, pool, made, 1, 0)
	slow := pastChallenge(t, pool, made, 40, 1)
	if err := db.UpsertPlayers(ctx, pool, []db.PlayerRow{{ID: me.ID, Name: me.Name}}); err != nil {
		t.Fatalf("UpsertPlayers: %v", err)
	}
	done := time.Now()
	attempts := []db.Attempt{
		{ChallengeID: quick.ID, PlayerID: me.ID, Solved: true, ClipLengthMS: 100, Pattern: markSolved, Guesses: []string{}, Hints: []string{}, CompletedAt: &done},
		{ChallengeID: slow.ID, PlayerID: me.ID, Step: 3, Solved: true, ClipLengthMS: 2000, Pattern: "xxxo", Guesses: []string{}, Hints: []string{"bpm"}, CompletedAt: &done},
	}
	for _, attempt := range attempts {
		if err := db.SaveAttempt(ctx, pool, attempt); err != nil {
			t.Fatalf("SaveAttempt: %v", err)
		}
	}

	within, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{WithinMS: 100}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory within: %v", err)
	}
	if len(within) != 1 || within[0].ClipLengthMS != 100 {
		t.Errorf("within 100ms = %+v, want only the fastest solve", within)
	}
	clean, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{HintKinds: []string{}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory no hints: %v", err)
	}
	if len(clean) != 1 || clean[0].Hints != 0 {
		t.Errorf("no hints = %+v, want only the unhinted solve", clean)
	}
	hinted, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{HintKinds: []string{"bpm"}}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory bpm hint: %v", err)
	}
	if len(hinted) != 1 || hinted[0].Hints != 1 {
		t.Errorf("bpm hint = %+v, want only the hinted solve", hinted)
	}
	recent, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{Since: "month"}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory window: %v", err)
	}
	for _, row := range recent {
		if row.Date < time.Now().UTC().AddDate(0, 0, -31).Format(time.DateOnly) {
			t.Errorf("this month = %+v, want nothing older than the window", recent)
		}
	}
}

func TestDailyHistorySearchesSubtitles(t *testing.T) {
	_, made, pool := newService(t)
	ctx := context.Background()
	me := lobby.Player{ID: db.NewID(), Name: "Me"}

	pastChallenge(t, pool, made, 1, 0)
	if _, err := pool.Exec(ctx, `UPDATE song SET subtitle = 'Hardcore Remix' WHERE id = $1`, made.songIDs[0]); err != nil {
		t.Fatalf("set subtitle: %v", err)
	}
	if err := db.UpsertPlayers(ctx, pool, []db.PlayerRow{{ID: me.ID, Name: me.Name}}); err != nil {
		t.Fatalf("UpsertPlayers: %v", err)
	}

	found, err := db.DailyHistory(ctx, pool, me.ID, db.BoardFilter{Search: "hardcore"}, len(Ladder), 50, 0)
	if err != nil {
		t.Fatalf("DailyHistory subtitle search: %v", err)
	}
	if len(found) != 1 || found[0].Subtitle != "Hardcore Remix" {
		t.Errorf("subtitle search = %+v, want the day whose track carries that subtitle", found)
	}
}
