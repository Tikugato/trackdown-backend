package lobby

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type panicCommand struct{}

func (panicCommand) apply(*Lobby) {
	panic("a bug deep in the round engine")
}

func TestAPanickingLobbyClosesWithoutTakingTheProcessDown(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	doomed, err := registry.Create(testConfig(Race, 3), Player{ID: "alice", Name: "Alice"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	healthy, err := registry.Create(testConfig(Race, 2), Player{ID: "bob", Name: "Bob"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	doomedEvents, cancelDoomed, err := doomed.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer cancelDoomed()
	healthyEvents, cancelHealthy, err := healthy.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer cancelHealthy()

	if err := doomed.Start(ctx, "alice", fakePicker{count: 3}, ""); err != nil {
		t.Fatalf("start doomed: %v", err)
	}
	if err := healthy.Start(ctx, "bob", fakePicker{count: 2}, ""); err != nil {
		t.Fatalf("start healthy: %v", err)
	}
	waitFor[RoundStarted](t, doomedEvents)
	waitFor[RoundStarted](t, healthyEvents)

	doomedCode := doomed.Code()
	if err := doomed.send(ctx, panicCommand{}); err != nil {
		t.Fatalf("send panic command: %v", err)
	}

	closed := waitFor[LobbyClosed](t, doomedEvents)
	if closed.Reason != "internal error" {
		t.Errorf("close reason = %q, want the panic to be reported as an internal error", closed.Reason)
	}

	deadline := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case _, more := <-doomedEvents:
			open = more
		case <-deadline:
			t.Fatal("the panicking lobby never closed its event stream")
		}
	}

	if _, err := doomed.Guess(ctx, "alice", "song 1"); err != ErrLobbyGone {
		t.Errorf("guessing in a collapsed lobby = %v, want ErrLobbyGone", err)
	}
	if _, err := doomed.Snapshot(ctx); err != ErrLobbyGone {
		t.Errorf("snapshotting a collapsed lobby = %v, want ErrLobbyGone", err)
	}

	freed := func() bool {
		for range 50 {
			if _, taken := registry.ByCode(doomedCode); !taken {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}()
	if !freed {
		t.Error("the collapsed lobby is still in the registry, so its code is stuck")
	}

	if _, err := healthy.Guess(ctx, "bob", "song 1"); err != nil {
		t.Fatalf("the surviving lobby stopped working: %v", err)
	}
	ended := waitFor[RoundEnded](t, healthyEvents)
	if ended.Outcome != "solved" {
		t.Errorf("surviving lobby round = %q, want solved", ended.Outcome)
	}

	third, err := registry.Create(testConfig(Bolt, 1), Player{ID: "carol", Name: "Carol"})
	if err != nil {
		t.Fatalf("the registry could not create a lobby after a panic: %v", err)
	}
	if err := third.Start(ctx, "carol", fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("a new lobby could not start after a panic: %v", err)
	}
}

func TestEveryLobbyCloseTellsItsClients(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	room, err := registry.Create(testConfig(Race, 1), Player{ID: "alice", Name: "Alice"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	events, cancel, err := room.Subscribe(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer cancel()

	registry.Remove(room.ID())

	closed := waitFor[LobbyClosed](t, events)
	if closed.Reason != "closed" {
		t.Errorf("close reason = %q, want closed for an ordinary shutdown", closed.Reason)
	}
}

func TestManyPanicsLeaveTheSchedulerClean(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	for i := range 20 {
		room, err := registry.Create(testConfig(Race, 3), Player{ID: fmt.Sprintf("p%d", i)})
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		if err := room.Start(ctx, fmt.Sprintf("p%d", i), fakePicker{count: 3}, ""); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		if err := room.send(ctx, panicCommand{}); err != nil {
			t.Fatalf("panic %d: %v", i, err)
		}
	}

	settled := func() bool {
		for range 100 {
			if registry.Count() == 0 && scheduler.Pending() == 0 {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}()
	if !settled {
		t.Errorf("after 20 panics the registry holds %d lobbies and the scheduler %d deadlines, want none",
			registry.Count(), scheduler.Pending())
	}
}

func gracefulConfig(mode Mode, rounds int, grace time.Duration) Config {
	config := testConfig(mode, rounds)
	config.EmptyGrace = grace
	return config
}

func TestAnEmptyLobbyClosesItselfAfterTheGrace(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	alice := Player{ID: "alice", Name: "Alice"}
	room, err := registry.Create(gracefulConfig(Race, 2, 200*time.Millisecond), alice)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	code := room.Code()
	events, cancel, err := room.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	if err := room.Leave(ctx, alice.ID, "disconnected"); err != nil {
		t.Fatalf("leave: %v", err)
	}

	if _, taken := registry.ByCode(code); !taken {
		t.Fatal("the lobby closed the instant it emptied, so a dropped connection could never reconnect")
	}

	closed := waitFor[LobbyClosed](t, events)
	if closed.Reason != "empty" {
		t.Errorf("close reason = %q, want empty", closed.Reason)
	}

	freed := func() bool {
		for range 50 {
			if _, taken := registry.ByCode(code); !taken {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}()
	if !freed {
		t.Error("the empty lobby is still registered, so its code is stuck forever")
	}
}

func TestReconnectingWithinTheGraceKeepsTheLobby(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	alice := Player{ID: "alice", Name: "Alice"}
	room, err := registry.Create(gracefulConfig(Race, 2, 400*time.Millisecond), alice)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	code := room.Code()

	if err := room.Leave(ctx, alice.ID, "disconnected"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := room.Join(ctx, alice); err != nil {
		t.Fatalf("rejoin: %v", err)
	}

	time.Sleep(600 * time.Millisecond)
	if _, taken := registry.ByCode(code); !taken {
		t.Error("the lobby closed even though someone reconnected inside the grace period")
	}
	if _, err := room.Snapshot(ctx); err != nil {
		t.Errorf("the reconnected lobby is unusable: %v", err)
	}
}

func TestAbandoningAGameStopsItRatherThanPlayingOn(t *testing.T) {
	ctx := context.Background()
	scheduler := NewScheduler()
	defer scheduler.Stop()
	registry := NewRegistry(scheduler, nil, quiet())
	defer registry.Shutdown()

	alice := Player{ID: "alice", Name: "Alice"}
	room, err := registry.Create(gracefulConfig(Race, 20, 200*time.Millisecond), alice)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	events, cancel, err := room.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	if err := room.Start(ctx, alice.ID, fakePicker{count: 20}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	if err := room.Leave(ctx, alice.ID, "disconnected"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	waitFor[GameEnded](t, events)

	var ordinal int
	var running bool
	inspect(t, room, func(l *Lobby) {
		ordinal = l.ordinal
		running = l.round != nil
	})
	if running {
		t.Error("a round is still running with nobody in the lobby")
	}
	if ordinal != 0 {
		t.Errorf("the game did not end, it is on round %d of 20 with nobody watching", ordinal)
	}
}
