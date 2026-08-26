package lobby

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func racyConfig(mode Mode, rounds int) Config {
	return Config{Settings: Settings{
		Mode:           mode,
		GuessTimeMS:    150,
		ClipLengthMS:   100,
		IntermissionMS: 1,
		PointsToWin:    10000,
		MaxRounds:      rounds,
		HintsEnabled:   true,
		PoolIDs:        []string{"pool"},
	}}
}

func playGame(t *testing.T, registry *Registry, index, seats, rounds int) bool {
	t.Helper()
	ctx := context.Background()

	mode := Race
	if index%2 == 0 {
		mode = Bolt
	}
	roster := make([]Player, seats)
	for seat := range seats {
		roster[seat] = Player{ID: fmt.Sprintf("p%d-%d", index, seat), Name: fmt.Sprintf("Player %d", seat)}
	}

	made, err := registry.Create(racyConfig(mode, rounds), roster[0])
	if err != nil {
		t.Errorf("lobby %d: create: %v", index, err)
		return false
	}
	defer registry.Remove(made.ID())

	events, cancel, err := made.Subscribe(ctx)
	if err != nil {
		t.Errorf("lobby %d: subscribe: %v", index, err)
		return false
	}
	defer cancel()

	for _, extra := range roster[1:] {
		if err := made.Join(ctx, extra); err != nil {
			t.Errorf("lobby %d: join: %v", index, err)
			return false
		}
	}
	if err := made.Start(ctx, roster[0].ID, fakePicker{count: rounds}, ""); err != nil {
		t.Errorf("lobby %d: start: %v", index, err)
		return false
	}

	deadline := time.After(30 * time.Second)
	for {
		select {
		case event, open := <-events:
			if !open {
				t.Errorf("lobby %d: event stream closed early", index)
				return false
			}
			switch typed := event.(type) {
			case RoundStarted:
				drivePlayers(ctx, made, roster, typed.Ordinal)
			case GameEnded:
				if len(typed.Standings) != seats {
					t.Errorf("lobby %d: %d standings, want %d", index, len(typed.Standings), seats)
					return false
				}
				return true
			}
		case <-deadline:
			t.Errorf("lobby %d: game never finished", index)
			return false
		}
	}
}

func drivePlayers(ctx context.Context, made *Lobby, roster []Player, ordinal int) {
	correct := fmt.Sprintf("song %d", ordinal)
	var wg sync.WaitGroup
	for seat, who := range roster {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch seat % 4 {
			case 0:
				made.Guess(ctx, who.ID, correct)
			case 1:
				made.Guess(ctx, who.ID, "completely unrelated words")
			case 2:
				made.Guess(ctx, who.ID, fmt.Sprintf("sang %d", ordinal))
				made.Hint(ctx, who.ID, "bpm")
			case 3:
				made.Hint(ctx, who.ID, "duration")
				made.Skip(ctx, who.ID)
				made.Snapshot(ctx)
			}
		}()
	}
	wg.Wait()
}

func TestFiftyConcurrentLobbiesPlayCompleteGames(t *testing.T) {
	const lobbies = 50
	const seats = 4
	const rounds = 5

	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	var finished atomic.Int64
	var wg sync.WaitGroup
	for index := range lobbies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if playGame(t, registry, index, seats, rounds) {
				finished.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := finished.Load(); got != lobbies {
		t.Errorf("%d of %d lobbies played a complete game", got, lobbies)
	}
	if left := registry.Count(); left != 0 {
		t.Errorf("registry still holds %d lobbies", left)
	}
	if pending := scheduler.Pending(); pending != 0 {
		t.Errorf("scheduler still holds %d deadlines after every game ended", pending)
	}
}

func TestLobbyClosesCleanlyMidRound(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 5, alice)

	if err := made.Start(ctx, alice.ID, fakePicker{count: 5}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	made.Close()

	if _, err := made.Guess(ctx, alice.ID, "song 1"); err != ErrLobbyGone {
		t.Errorf("guess after close = %v, want ErrLobbyGone", err)
	}
	if _, err := made.Snapshot(ctx); err != ErrLobbyGone {
		t.Errorf("snapshot after close = %v, want ErrLobbyGone", err)
	}
}
