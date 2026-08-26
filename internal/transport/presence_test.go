package transport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type headerMembers map[string]lobby.Player

func (m headerMembers) Principal(r *http.Request) (lobby.Player, error) {
	if player, ok := m[r.Header.Get("X-Player")]; ok {
		return player, nil
	}
	return lobby.Player{}, errors.New("no session")
}

type fakeFriends map[string][]string

func (f fakeFriends) FriendIDs(_ context.Context, playerID string) ([]string, error) {
	return f[playerID], nil
}

func (f fakeFriends) MarkSeen(_ context.Context, _ string) error {
	return nil
}

func (h *harness) dialAs(t *testing.T, who string) *client {
	t.Helper()
	url := "ws" + strings.TrimPrefix(h.server.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: http.Header{"X-Player": {who}}})
	if err != nil {
		t.Fatalf("dial as %s: %v", who, err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	return &client{t: t, conn: conn}
}

func TestFriendsSeeEachOtherComeAndGo(t *testing.T) {
	alice := lobby.Player{ID: uuid.NewString(), Name: "Alice", FriendsCanJoin: true}
	bob := lobby.Player{ID: uuid.NewString(), Name: "Bob"}
	h := newHarnessWith(t, headerMembers{"alice": alice, "bob": bob}, fakeFriends{alice.ID: {bob.ID}, bob.ID: {alice.ID}})

	a := h.dialAs(t, "alice")
	a.hello("Alice")
	b := h.dialAs(t, "bob")
	b.hello("Bob")

	arrived := decode[FriendPresenceData](t, a.await(EventFriendPresence))
	if arrived.PlayerID != bob.ID || !arrived.Online || arrived.Code != "" {
		t.Fatalf("alice heard %+v, want bob online with no code because he does not let friends join", arrived)
	}

	a.send(TypeCreate, createData())
	room := decode[LobbyData](t, a.await(EventLobby))
	moved := decode[FriendPresenceData](t, b.await(EventFriendPresence))
	if moved.PlayerID != alice.ID || !moved.Online || moved.Code != room.Code {
		t.Fatalf("bob heard %+v, want alice online in %s because she lets friends join", moved, room.Code)
	}

	a.send(TypeInvite, InviteData{PlayerID: bob.ID})
	invited := decode[InvitedData](t, b.await(EventInvited))
	if invited.PlayerID != alice.ID || invited.Name != "Alice" || invited.Code != room.Code {
		t.Fatalf("invite = %+v, want alice's code", invited)
	}

	a.send(TypeInvite, InviteData{PlayerID: uuid.NewString()})
	if refused := a.await(EventError); !strings.Contains(string(refused.Data), "not online") {
		t.Fatalf("inviting a stranger was not refused: %s", refused.Data)
	}

	b.conn.Close(websocket.StatusNormalClosure, "")
	gone := decode[FriendPresenceData](t, a.await(EventFriendPresence))
	if gone.PlayerID != bob.ID || gone.Online {
		t.Fatalf("alice heard %+v after bob left, want him offline", gone)
	}
}

func TestGuestsHaveNoPresenceAndCannotInvite(t *testing.T) {
	h := newHarness(t)
	guest := h.dial(t)
	guest.hello("Guest")
	guest.send(TypeCreate, createData())
	guest.await(EventLobby)

	guest.send(TypeInvite, InviteData{PlayerID: uuid.NewString()})
	if refused := guest.await(EventError); !strings.Contains(string(refused.Data), "Discord") {
		t.Fatalf("guest invite was not refused for the right reason: %s", refused.Data)
	}
	if statuses := h.presence.Of([]string{guest.playerID}); statuses[guest.playerID].Online {
		t.Fatal("a guest was registered as present")
	}
	time.Sleep(10 * time.Millisecond)
}
