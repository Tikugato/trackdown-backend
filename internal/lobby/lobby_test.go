package lobby

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/tikugato/trackdown-backend/internal/matching"
)

type fakePicker struct {
	count int
}

func (p fakePicker) Count(_ context.Context, pools []PoolPick) (map[string]int, error) {
	counts := make(map[string]int, len(pools))
	for _, pick := range pools {
		counts[pick.ID] = 1000
	}
	return counts, nil
}

func (p fakePicker) Suggest(_ context.Context, _ []PoolPick, _ string, _ int) ([]Suggestion, error) {
	return nil, nil
}

func (p fakePicker) Pick(_ context.Context, _ []PoolPick, want int, _ string) ([]Track, error) {
	total := p.count
	if total == 0 {
		total = want
	}
	tracks := make([]Track, 0, total)
	for i := range total {
		title := fmt.Sprintf("song %d", i+1)
		tracks = append(tracks, Track{
			SongID:   fmt.Sprintf("song-%d", i+1),
			Duration: 200 * time.Second,
			Objective: TitleObjective{
				Title:     title,
				Artist:    "Camellia",
				Mapper:    "Mayple",
				Candidate: matching.Candidate{Aliases: []string{title}, Artist: "Camellia"},
				Available: []Hint{{Kind: "bpm", Value: "180"}, {Kind: "duration", Value: "200s"}},
			},
		})
	}
	return tracks, nil
}

type inspectCommand struct {
	look  func(*Lobby)
	reply chan struct{}
}

func (c inspectCommand) apply(l *Lobby) {
	c.look(l)
	close(c.reply)
}

func inspect(t *testing.T, l *Lobby, look func(*Lobby)) {
	t.Helper()
	reply := make(chan struct{})
	if err := l.send(context.Background(), inspectCommand{look: look, reply: reply}); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	<-reply
}

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testConfig(mode Mode, rounds int) Config {
	return Config{Settings: Settings{
		Mode:           mode,
		GuessTimeMS:    300,
		ClipLengthMS:   100,
		IntermissionMS: 1,
		PointsToWin:    1000,
		MaxRounds:      rounds,
		HintsEnabled:   true,
		PoolIDs:        []string{"pool"},
	}}
}

func newTestLobby(t *testing.T, mode Mode, rounds int, players ...Player) (*Lobby, <-chan Event) {
	t.Helper()
	scheduler := NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := NewRegistry(scheduler, nil, quiet())
	t.Cleanup(registry.Shutdown)

	made, err := registry.Create(testConfig(mode, rounds), players[0])
	if err != nil {
		t.Fatalf("create lobby: %v", err)
	}
	events, cancel, err := made.Subscribe(context.Background())
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	t.Cleanup(cancel)
	for _, extra := range players[1:] {
		if err := made.Join(context.Background(), extra); err != nil {
			t.Fatalf("join: %v", err)
		}
	}
	return made, events
}

func waitFor[T Event](t *testing.T, events <-chan Event) T {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Fatalf("event stream closed while waiting for %T", *new(T))
			}
			if matched, ok := event.(T); ok {
				return matched
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %T", *new(T))
		}
	}
}

func TestBoltFirstCorrectGuessEndsTheRound(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Bolt, 3, alice, bob)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 3}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	result, err := made.Guess(ctx, bob.ID, "song 1")
	if err != nil {
		t.Fatalf("guess: %v", err)
	}
	if result.Verdict != "hit" || result.Points != 1 {
		t.Errorf("bolt solve = %+v, want a hit worth 1 point", result)
	}
	ended := waitFor[RoundEnded](t, events)
	if ended.Outcome != "solved" || ended.Ordinal != 1 {
		t.Errorf("round ended as %+v, want round 1 solved", ended)
	}
	if ended.Scores["bob"] != 1 || ended.Scores["alice"] != 0 {
		t.Errorf("scores = %v, want bob 1 and alice 0", ended.Scores)
	}
}

func TestRaceLetsEveryoneScoreAndRewardsSpeed(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Race, 1, alice, bob)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	fast, err := made.Guess(ctx, alice.ID, "song 1")
	if err != nil {
		t.Fatalf("alice guess: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	slow, err := made.Guess(ctx, bob.ID, "song 1")
	if err != nil {
		t.Fatalf("bob guess: %v", err)
	}

	if fast.Points <= 0 || slow.Points <= 0 {
		t.Fatalf("both solvers should score, got %d and %d", fast.Points, slow.Points)
	}
	if fast.Points <= slow.Points {
		t.Errorf("faster solve scored %d, slower scored %d, want the faster one higher", fast.Points, slow.Points)
	}
	ended := waitFor[RoundEnded](t, events)
	if ended.Outcome != "solved" {
		t.Errorf("outcome = %q, want solved once everyone had it", ended.Outcome)
	}
}

func TestNearMissIsFreeAndPrivate(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	result, err := made.Guess(ctx, alice.ID, "sang 1")
	if err != nil {
		t.Fatalf("guess: %v", err)
	}
	if result.Verdict != "near_miss" {
		t.Fatalf("verdict = %q, want near_miss", result.Verdict)
	}

	var wrong, near int
	inspect(t, made, func(l *Lobby) {
		wrong = l.round.wrong["alice"]
		near = l.round.near["alice"]
	})
	if wrong != 0 {
		t.Errorf("near miss counted %d wrong guesses, want 0 so it never feeds the spam multiplier", wrong)
	}
	if near != 1 {
		t.Errorf("near miss counter = %d, want 1", near)
	}

	select {
	case event := <-events:
		t.Errorf("near miss broadcast %T to the lobby, it should only reach the guesser", event)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHintsAreIdempotent(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Race, 1, alice, bob)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	for range 4 {
		if err := made.Hint(ctx, alice.ID, "bpm"); err != nil {
			t.Fatalf("hint: %v", err)
		}
	}
	if err := made.Hint(ctx, bob.ID, "bpm"); err != nil {
		t.Fatalf("hint: %v", err)
	}
	revealed := waitFor[HintRevealed](t, events)
	if revealed.Kind != "bpm" || revealed.Value != "180" {
		t.Errorf("hint = %+v, want bpm 180", revealed)
	}
	select {
	case event := <-events:
		if _, repeated := event.(HintRevealed); repeated {
			t.Error("the same hint was revealed twice")
		}
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSolvedPlayersCannotRevealHints(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Race, 1, alice, bob)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("alice guess: %v", err)
	}
	if err := made.Hint(ctx, alice.ID, "bpm"); err != nil {
		t.Fatalf("hint: %v", err)
	}

	var log []HintRecord
	inspect(t, made, func(l *Lobby) {
		log = slices.Clone(l.round.hintLog)
	})
	if len(log) != 0 {
		t.Errorf("hint log = %+v, want nothing revealed after alice already had it", log)
	}

	if err := made.Hint(ctx, bob.ID, "bpm"); err != nil {
		t.Fatalf("bob hint: %v", err)
	}
	revealed := waitFor[HintRevealed](t, events)
	if revealed.Requested != bob.ID {
		t.Errorf("hint requested by %q, want bob who is still guessing", revealed.Requested)
	}
}

func TestSkipInBoltNeedsEveryone(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	carol := Player{ID: "carol", Name: "Carol"}
	made, events := newTestLobby(t, Bolt, 2, alice, bob, carol)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	for _, voter := range []Player{alice, bob} {
		if err := made.Skip(ctx, voter.ID); err != nil {
			t.Fatalf("skip: %v", err)
		}
		if voted := waitFor[SkipVoted](t, events); voted.PlayerID != voter.ID {
			t.Errorf("skip vote announced for %q, want %q", voted.PlayerID, voter.ID)
		}
	}
	if !roundRunning(t, made) {
		t.Fatal("two votes out of three ended a bolt round")
	}
	if err := made.Skip(ctx, carol.ID); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if ended := waitFor[RoundEnded](t, events); ended.Outcome != "skipped" {
		t.Errorf("outcome = %q, want skipped", ended.Outcome)
	}
}

func TestSkipInRaceOnlyCountsPlayersStillGuessing(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	carol := Player{ID: "carol", Name: "Carol"}
	made, events := newTestLobby(t, Race, 2, alice, bob, carol)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	if _, err := made.Guess(ctx, bob.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	if err := made.Skip(ctx, bob.ID); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if err := made.Skip(ctx, alice.ID); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if !roundRunning(t, made) {
		t.Fatal("a solved player's vote counted towards the skip")
	}
	if err := made.Skip(ctx, carol.ID); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if ended := waitFor[RoundEnded](t, events); ended.Outcome != "skipped" {
		t.Errorf("outcome = %q, want skipped", ended.Outcome)
	}
}

func TestLeavingDropsYouFromTheSkipVote(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	carol := Player{ID: "carol", Name: "Carol"}
	made, events := newTestLobby(t, Race, 2, alice, bob, carol)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	for _, voter := range []Player{alice, bob} {
		if err := made.Skip(ctx, voter.ID); err != nil {
			t.Fatalf("skip: %v", err)
		}
	}
	if !roundRunning(t, made) {
		t.Fatal("the round ended before the last player had a say")
	}
	if err := made.Leave(ctx, carol.ID, "left"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if ended := waitFor[RoundEnded](t, events); ended.Outcome != "skipped" {
		t.Errorf("outcome = %q, want skipped once the holdout left", ended.Outcome)
	}
}

func roundRunning(t *testing.T, made *Lobby) bool {
	t.Helper()
	var running bool
	inspect(t, made, func(l *Lobby) { running = l.round != nil && l.round.ordinal == 1 })
	return running
}

func TestRoundTimesOutOnItsOwn(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	ended := waitFor[RoundEnded](t, events)
	if ended.Outcome != "timeout" {
		t.Errorf("outcome = %q, want timeout", ended.Outcome)
	}
	waitFor[GameEnded](t, events)
}

func TestGuessCooldownRejectsSpam(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	if _, err := made.Guess(ctx, alice.ID, "nowhere near"); err != nil {
		t.Fatalf("first guess: %v", err)
	}
	if _, err := made.Guess(ctx, alice.ID, "also wrong"); err != ErrTooSoon {
		t.Errorf("second guess error = %v, want ErrTooSoon", err)
	}
}

func TestPointsToWinEndsTheGameEarly(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 10, alice)

	inspect(t, made, func(l *Lobby) { l.config.PointsToWin = 1 })
	if err := made.Start(ctx, alice.ID, fakePicker{count: 10}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	finished := waitFor[GameEnded](t, events)
	if len(finished.Standings) != 1 || finished.Standings[0].Place != 1 || finished.Standings[0].Score != 1 {
		t.Errorf("standings = %+v, want alice first with 1 point", finished.Standings)
	}
}

func TestSingleplayerIsJustALobbyWithOnePlayer(t *testing.T) {
	ctx := context.Background()
	solo := Player{ID: "solo", Name: "Solo"}
	made, events := newTestLobby(t, Race, 2, solo)

	if err := made.Start(ctx, solo.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	for round := 1; round <= 2; round++ {
		waitFor[RoundStarted](t, events)
		if _, err := made.Guess(ctx, solo.ID, fmt.Sprintf("song %d", round)); err != nil {
			t.Fatalf("round %d guess: %v", round, err)
		}
		ended := waitFor[RoundEnded](t, events)
		if ended.Outcome != "solved" {
			t.Errorf("round %d outcome = %q, want solved", round, ended.Outcome)
		}
	}
	finished := waitFor[GameEnded](t, events)
	if len(finished.Standings) != 1 || finished.Standings[0].Score <= 0 {
		t.Errorf("standings = %+v, want one player with points", finished.Standings)
	}
}

func TestScoringFormulas(t *testing.T) {
	if got := award(Bolt, 1, 30, 5, 3); got != 1 {
		t.Errorf("bolt award = %d, want a flat 1", got)
	}
	if got := award(Race, 0, 30, 0, 1); got != 100 {
		t.Errorf("instant race solve = %d, want 100", got)
	}
	if got := award(Race, 30, 30, 0, 1); got != 40 {
		t.Errorf("last-second race solve = %d, want 40", got)
	}
	if got := award(Race, 0, 30, 4, 1); got != 80 {
		t.Errorf("instant solve after 4 wrong guesses = %d, want 80", got)
	}
	if got := award(Race, 0, 30, 0, 2); got != 90 {
		t.Errorf("second place award = %d, want 90, one step behind first", got)
	}
	if got := award(Race, 0, 30, 0, 9); got != 60 {
		t.Errorf("ninth place award = %d, want the 60 floor", got)
	}
	if got := award(Race, 0, 30, 20, 1); got != 50 {
		t.Errorf("spam multiplier floor = %d, want 50", got)
	}
}

func TestIntermissionDelaysTheNextRound(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 2, alice)

	inspect(t, made, func(l *Lobby) { l.config.IntermissionMS = 400 })
	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	waitFor[RoundEnded](t, events)

	breather := waitFor[Intermission](t, events)
	if breather.NextOrdinal != 2 {
		t.Errorf("intermission announced round %d, want 2", breather.NextOrdinal)
	}
	gap := time.Until(breather.ResumesAt)
	if gap <= 0 || gap > 400*time.Millisecond {
		t.Errorf("intermission resumes in %v, want a pause of up to 400ms", gap)
	}

	started := time.Now()
	waitFor[RoundStarted](t, events)
	if waited := time.Since(started); waited < 200*time.Millisecond {
		t.Errorf("the next round arrived after %v, want it held back by the intermission", waited)
	}
}

func TestFinalRoundBreathesBeforeTheGameEnds(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 1, alice)

	inspect(t, made, func(l *Lobby) { l.config.IntermissionMS = 400 })
	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	waitFor[RoundEnded](t, events)
	waitFor[Intermission](t, events)

	started := time.Now()
	waitFor[GameEnded](t, events)
	if waited := time.Since(started); waited < 200*time.Millisecond {
		t.Errorf("the game ended after %v, want it held back by the intermission", waited)
	}
}

func TestNoIntermissionRunsRoundsBackToBack(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 2, alice)

	inspect(t, made, func(l *Lobby) { l.config.IntermissionMS = 0 })
	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	waitFor[RoundEnded](t, events)

	started := time.Now()
	waitFor[RoundStarted](t, events)
	if waited := time.Since(started); waited > 100*time.Millisecond {
		t.Errorf("with no intermission the next round took %v, want it immediate", waited)
	}
}

func TestRoundEndRevealsTheTrackAndNothingBefore(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 1, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	started := waitFor[RoundStarted](t, events)
	if started.Mask.Title != 0 {
		t.Errorf("mask %d was sent with masking disabled", started.Mask.Title)
	}

	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != nil {
		t.Fatalf("guess: %v", err)
	}
	ended := waitFor[RoundEnded](t, events)
	if ended.Track.Title != "song 1" {
		t.Errorf("reveal title = %q, want the track", ended.Track.Title)
	}
	if ended.Track.Artist != "Camellia" {
		t.Errorf("reveal artist = %q, want Camellia", ended.Track.Artist)
	}
	if ended.Track.Mapper != "Mayple" {
		t.Errorf("reveal mapper = %q, want Mayple", ended.Track.Mapper)
	}
}

func TestTimeoutStillRevealsTheTrack(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	ended := waitFor[RoundEnded](t, events)
	if ended.Outcome != "timeout" {
		t.Fatalf("outcome = %q, want timeout", ended.Outcome)
	}
	if ended.Track.Title == "" {
		t.Error("nobody got it and nobody was told what it was, which is the worst case")
	}
}

func TestMaskGivesWordCountOnly(t *testing.T) {
	if got := wordsIn("Bubblegum Bitch"); got != 2 {
		t.Errorf("mask = %d, want a count of words and nothing about their lengths", got)
	}
	if got := wordsIn("M◇◇nlit"); got != 1 {
		t.Errorf("mask = %d, want one word", got)
	}
	for _, title := range []string{"a", "Snow", "Bubblegum", "Extraordinary"} {
		if got := wordsIn(title); got != 1 {
			t.Errorf("mask of %q = %d, want every single-word title to count the same", title, got)
		}
	}
	if got := wordsIn(""); got != 0 {
		t.Errorf("mask of nothing = %d, want zero", got)
	}

	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)
	inspect(t, made, func(l *Lobby) { l.config.MaskEnabled = true })

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	started := waitFor[RoundStarted](t, events)
	if started.Mask.Title != 2 {
		t.Errorf("mask = %d, want two words", started.Mask.Title)
	}
}

func TestOnlyTheHostChangesSettingsAndNotMidRound(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Race, 2, alice, bob)

	wanted := testConfig(Bolt, 5).Settings
	wanted.HintsEnabled = false

	if err := made.UpdateSettings(ctx, bob.ID, wanted); err != ErrNotHost {
		t.Errorf("a non-host changed settings, got %v", err)
	}
	if err := made.UpdateSettings(ctx, alice.ID, wanted); err != nil {
		t.Fatalf("host could not change settings: %v", err)
	}
	changed := waitFor[SettingsChanged](t, events)
	if changed.Settings.Mode != Bolt || changed.Settings.HintsEnabled {
		t.Errorf("broadcast settings = %+v, want bolt with hints off", changed.Settings)
	}
	if changed.By != alice.ID {
		t.Errorf("change attributed to %q, want alice", changed.By)
	}

	snapshot, err := made.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Settings.Mode != Bolt {
		t.Errorf("snapshot still reports %q, want the new mode", snapshot.Settings.Mode)
	}

	if err := made.Start(ctx, alice.ID, fakePicker{count: 5}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if err := made.UpdateSettings(ctx, alice.ID, wanted); err != ErrRoundRunning {
		t.Errorf("settings changed mid-round, got %v", err)
	}
}

func TestInvalidSettingsAreRejected(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, _ := newTestLobby(t, Race, 2, alice)

	broken := testConfig(Race, 2).Settings
	broken.ClipLengthMS = broken.GuessTimeMS + 1
	if err := made.UpdateSettings(ctx, alice.ID, broken); err == nil {
		t.Error("a clip longer than the guess window was accepted")
	}

	empty := testConfig(Race, 2).Settings
	empty.PoolIDs = nil
	if err := made.UpdateSettings(ctx, alice.ID, empty); err == nil {
		t.Error("settings with no pools were accepted")
	}
}

func offsetsForSeed(t *testing.T, seed string, rounds int) []time.Duration {
	t.Helper()
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, rounds, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: rounds}, seed); err != nil {
		t.Fatalf("start: %v", err)
	}
	started := waitFor[GameStarted](t, events)
	if started.Seed != seed {
		t.Fatalf("game reported seed %q, want %q", started.Seed, seed)
	}

	var offsets []time.Duration
	for round := 1; round <= rounds; round++ {
		offsets = append(offsets, waitFor[RoundStarted](t, events).ClipOffset)
		if _, err := made.Guess(ctx, alice.ID, fmt.Sprintf("song %d", round)); err != nil {
			t.Fatalf("guess %d: %v", round, err)
		}
		waitFor[RoundEnded](t, events)
	}
	return offsets
}

func TestSameSeedReplaysTheSameClipOffsets(t *testing.T) {
	first := offsetsForSeed(t, "replay-me", 3)
	second := offsetsForSeed(t, "replay-me", 3)

	if fmt.Sprint(first) != fmt.Sprint(second) {
		t.Errorf("same seed gave different offsets:\n  %v\n  %v", first, second)
	}
	for _, offset := range first {
		if offset <= 0 {
			t.Fatalf("offsets look degenerate: %v", first)
		}
	}

	other := offsetsForSeed(t, "a-different-seed", 3)
	if fmt.Sprint(first) == fmt.Sprint(other) {
		t.Errorf("two different seeds produced identical offsets %v, which means the seed is being ignored", first)
	}
}

func TestAGeneratedSeedIsReportedAndUsable(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Bolt, 2, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	started := waitFor[GameStarted](t, events)
	if started.Seed == "" {
		t.Fatal("a game started without a seed, so it can never be replayed")
	}
	if len(started.Seed) < 8 {
		t.Errorf("generated seed %q looks too short to be unguessable", started.Seed)
	}

	replayed := offsetsForSeed(t, started.Seed, 2)
	first := waitFor[RoundStarted](t, events).ClipOffset
	if replayed[0] != first {
		t.Errorf("replaying the reported seed gave %v, want the original %v", replayed[0], first)
	}
}

type enrichingPicker struct {
	fakePicker
	attached chan string
}

func (p enrichingPicker) Prepare(ctx context.Context, tracks []Track, attach HintSink) {
	for _, track := range tracks {
		if err := attach(track.SongID, Hint{Kind: "stars", Value: "Expert+: 9.99"}); err != nil {
			return
		}
		select {
		case p.attached <- track.SongID:
		default:
		}
	}
}

func TestALateHintStillReachesItsRound(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 2, alice)

	picker := enrichingPicker{fakePicker: fakePicker{count: 2}, attached: make(chan string, 4)}
	if err := made.Start(ctx, alice.ID, picker, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	deadline := time.After(5 * time.Second)
	for range 2 {
		select {
		case <-picker.attached:
		case <-deadline:
			t.Fatal("enrichment never attached its hints")
		}
	}

	if err := made.Hint(ctx, alice.ID, "stars"); err != nil {
		t.Fatalf("hint: %v", err)
	}
	revealed := waitFor[HintRevealed](t, events)
	if revealed.Kind != "stars" || revealed.Value != "Expert+: 9.99" {
		t.Errorf("hint = %+v, want the late stars value on the round already running", revealed)
	}
}

func TestAttachedHintsDoNotDuplicate(t *testing.T) {
	base := TitleObjective{Available: []Hint{{Kind: "bpm", Value: "180"}}}

	once := base.WithHint(Hint{Kind: "stars", Value: "Hard: 5.00"})
	if len(once.Hints()) != 2 {
		t.Fatalf("hints = %v, want the stars hint added", once.Hints())
	}
	twice := once.WithHint(Hint{Kind: "stars", Value: "Hard: 9.99"})
	if len(twice.Hints()) != 2 {
		t.Errorf("hints = %v, want the second stars hint ignored", twice.Hints())
	}
	if len(base.Hints()) != 1 {
		t.Errorf("the original objective was mutated: %v", base.Hints())
	}
}

func TestAttachingToAClosedLobbyStopsEnrichment(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, _ := newTestLobby(t, Race, 2, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	made.Close()

	if err := made.AttachHint("song-1", Hint{Kind: "stars", Value: "Hard: 5.00"}); err != ErrLobbyGone {
		t.Errorf("attaching to a closed lobby = %v, want ErrLobbyGone so enrichment stops", err)
	}
}

func TestANewerConnectionKeepsYouSeatedWhenTheOldOneDrops(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events := newTestLobby(t, Race, 1, alice, bob)
	waitFor[PlayerJoined](t, events)

	if err := made.Join(ctx, bob); err != nil {
		t.Fatalf("second join: %v", err)
	}
	if err := made.Leave(ctx, bob.ID, "disconnected"); err != nil {
		t.Fatalf("first leave: %v", err)
	}
	for {
		select {
		case event := <-events:
			if _, left := event.(PlayerLeft); left {
				t.Fatal("bob was announced as gone while his newer connection was still attached")
			}
			continue
		default:
		}
		break
	}
	var here []string
	inspect(t, made, func(l *Lobby) { here = l.present() })
	if len(here) != 2 {
		t.Fatalf("present = %v, want alice and bob", here)
	}

	if err := made.Leave(ctx, bob.ID, "disconnected"); err != nil {
		t.Fatalf("second leave: %v", err)
	}
	if left := waitFor[PlayerLeft](t, events); left.PlayerID != bob.ID {
		t.Errorf("left = %q, want bob once his last connection dropped", left.PlayerID)
	}
}

func TestClipOffsetNeverLandsInTheLastFifteenSeconds(t *testing.T) {
	rng := RNGFor("tail-check")
	duration, clip := 60*time.Second, 5*time.Second
	for i := 0; i < 10000; i++ {
		offset := ClipOffset(rng, duration, clip)
		if offset+clip > duration-ClipTailReserve {
			t.Fatalf("offset %v puts a %v clip inside the last %v of a %v track", offset, clip, ClipTailReserve, duration)
		}
	}
}

func TestClipOffsetStillPlaysTracksShorterThanTheTailReserve(t *testing.T) {
	rng := RNGFor("short-track")
	duration, clip := 12*time.Second, 5*time.Second
	for i := 0; i < 1000; i++ {
		offset := ClipOffset(rng, duration, clip)
		if offset < 0 || offset+clip > duration {
			t.Fatalf("offset %v runs a %v clip past the end of a %v track", offset, clip, duration)
		}
	}
	if ClipOffset(rng, 3*time.Second, clip) != 0 {
		t.Error("a track shorter than the clip should start at zero")
	}
}
