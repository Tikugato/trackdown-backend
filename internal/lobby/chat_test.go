package lobby

import (
	"context"
	"strings"
	"sync"
	"testing"
)

type chatSink struct {
	discard
	mu      sync.Mutex
	flushed [][]ChatRecord
}

func (s *chatSink) LobbyChat(record LobbyChatRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushed = append(s.flushed, record.Messages)
}

func (s *chatSink) batches() [][]ChatRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushed
}

func chattyLobby(t *testing.T, players ...Player) (*Lobby, <-chan Event, *chatSink) {
	t.Helper()
	scheduler := NewScheduler()
	t.Cleanup(scheduler.Stop)
	sink := &chatSink{}
	registry := NewRegistry(scheduler, sink, quiet())
	t.Cleanup(registry.Shutdown)

	made, err := registry.Create(testConfig(Race, 1), players[0])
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
	return made, events, sink
}

func TestChatFlowsWhileNoRoundIsRunning(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	bob := Player{ID: "bob", Name: "Bob"}
	made, events, sink := chattyLobby(t, alice, bob)

	if err := made.Chat(ctx, bob.ID, "  hey everyone  "); err != nil {
		t.Fatalf("chat in an open lobby: %v", err)
	}
	said := waitFor[Said](t, events)
	if said.PlayerID != bob.ID || said.Text != "hey everyone" {
		t.Errorf("broadcast = %+v, want bob's trimmed message", said)
	}
	if err := made.Chat(ctx, bob.ID, "   "); err != ErrEmptyText {
		t.Errorf("blank message error = %v, want ErrEmptyText", err)
	}
	if err := made.Chat(ctx, bob.ID, strings.Repeat("é", maxTextRunes+1)); err != ErrTooLong {
		t.Errorf("long message error = %v, want ErrTooLong", err)
	}
	if err := made.Chat(ctx, "stranger", "hi"); err != ErrUnknownPlayer {
		t.Errorf("outsider error = %v, want ErrUnknownPlayer", err)
	}

	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)
	if err := made.Chat(ctx, bob.ID, "is this camellia"); err != ErrMidRound {
		t.Errorf("chat during a round error = %v, want ErrMidRound so the guess box stays the only channel", err)
	}

	batches := sink.batches()
	if len(batches) != 1 || len(batches[0]) != 1 || batches[0][0].Text != "hey everyone" {
		t.Errorf("flushed %+v at game start, want the one lobby message", batches)
	}
}

func TestChatFlushesWhenTheLobbyCloses(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events, sink := chattyLobby(t, alice)

	for _, line := range []string{"one", "two"} {
		if err := made.Chat(ctx, alice.ID, line); err != nil {
			t.Fatalf("chat: %v", err)
		}
	}
	made.Close()
	waitFor[LobbyClosed](t, events)

	batches := sink.batches()
	if len(batches) != 1 || len(batches[0]) != 2 {
		t.Errorf("flushed %+v on close, want both messages in one batch", batches)
	}
}

func TestGuessesAreCleanedLikeChat(t *testing.T) {
	ctx := context.Background()
	alice := Player{ID: "alice", Name: "Alice"}
	made, events := newTestLobby(t, Race, 1, alice)
	if err := made.Start(ctx, alice.ID, fakePicker{count: 1}, ""); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitFor[RoundStarted](t, events)

	if _, err := made.Guess(ctx, alice.ID, "   "); err != ErrEmptyText {
		t.Errorf("blank guess error = %v, want ErrEmptyText", err)
	}
	if _, err := made.Guess(ctx, alice.ID, "  nowhere near  "); err != nil {
		t.Fatalf("guess: %v", err)
	}
	if said := waitFor[Said](t, events); said.Text != "nowhere near" {
		t.Errorf("broadcast miss = %q, want it trimmed", said.Text)
	}
}
