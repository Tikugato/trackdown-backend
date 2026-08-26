package transport

import (
	"errors"
	"net/http"
	"testing"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type fakeMembers struct {
	player lobby.Player
}

func (f fakeMembers) Principal(_ *http.Request) (lobby.Player, error) {
	if f.player.ID == "" {
		return lobby.Player{}, errors.New("not signed in")
	}
	return f.player, nil
}

func member() lobby.Player {
	return lobby.Player{ID: "01a03564-81aa-7b60-a16c-c13b1501d4e6", Name: "Tikugato", IsGuest: false}
}

func TestHelloCannotClaimMembership(t *testing.T) {
	h := newHarness(t)
	liar := h.dial(t)

	welcome := liar.hello("Tikugato")
	if welcome.Account != lobby.AccountGuest {
		t.Errorf("account = %q, want %q: a hello with no session cookie must never be a member", welcome.Account, lobby.AccountGuest)
	}
	if welcome.Resume == "" {
		t.Error("a guest was welcomed without a resume token")
	}
	if welcome.PlayerID == member().ID {
		t.Error("a hello was able to pick its own player id")
	}
}

func TestASignedInRequestIsAMember(t *testing.T) {
	h := newHarnessAs(t, fakeMembers{player: member()})
	who := h.dial(t)

	welcome := who.hello("Someone Else")
	if welcome.PlayerID != member().ID {
		t.Errorf("player id = %q, want the id the cookie resolved to (%q)", welcome.PlayerID, member().ID)
	}
	if welcome.Name != member().Name {
		t.Errorf("name = %q, want the stored name %q, not the one hello asked for", welcome.Name, member().Name)
	}
	if welcome.Account != lobby.AccountDiscord {
		t.Errorf("account = %q, want %q", welcome.Account, lobby.AccountDiscord)
	}
	if welcome.Resume != "" {
		t.Error("a member was handed a guest resume token, which is a second identity path")
	}
}

func TestTheSameSessionKeepsThePlayerIDAcrossConnections(t *testing.T) {
	h := newHarnessAs(t, fakeMembers{player: member()})

	first := h.dial(t).hello("Tikugato")
	second := h.dial(t).hello("Tikugato")
	if first.PlayerID != second.PlayerID {
		t.Errorf("player id changed between connections: %q then %q", first.PlayerID, second.PlayerID)
	}
}

func TestAGuestResumesThroughTheSameResolver(t *testing.T) {
	book := newIdentityBook(nil)

	guest, token := book.resolve(lobby.Player{}, HelloData{Name: "Someone"})
	if !guest.IsGuest || token == "" {
		t.Errorf("resolved %+v with token %q, want a guest holding a resume token", guest, token)
	}
	resumed, _ := book.resolve(lobby.Player{}, HelloData{Name: "Someone", Resume: token})
	if resumed.ID != guest.ID || !resumed.IsGuest {
		t.Errorf("resumed %+v, want the same guest back", resumed)
	}
}

func TestAMemberKeepsTheirColourChoice(t *testing.T) {
	book := newIdentityBook(nil)

	chosen, _ := book.resolve(member(), HelloData{Name: "Nope", Colour: "#ff0000"})
	if chosen.Colour != "#ff0000" {
		t.Errorf("colour = %q, want the one the client picked", chosen.Colour)
	}
	if chosen.Name != member().Name {
		t.Errorf("name = %q, want the stored name to survive a hello", chosen.Name)
	}
}

func TestOnlyARealHexColourIsKept(t *testing.T) {
	book := newIdentityBook(nil)

	kept, _ := book.resolve(lobby.Player{}, HelloData{Name: "Someone", Colour: "#D0453B"})
	if kept.Colour != "#d0453b" {
		t.Errorf("colour = %q, want the hex lowercased", kept.Colour)
	}
	for _, junk := range []string{"red", "#xyzxyz", "#d0453", "d0453b", "'; DROP TABLE player; --", "#d0453bb"} {
		dropped, _ := book.resolve(lobby.Player{}, HelloData{Name: "Someone", Colour: junk})
		if dropped.Colour != "" {
			t.Errorf("colour %q was accepted as %q, want it dropped before it reaches the colour CHECK", junk, dropped.Colour)
		}
	}
}

func TestChangingYourColourReachesTheOthersInTheLobby(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")
	host.send(TypeCreate, createData())
	host.await(EventLobby)

	guest := h.dial(t)
	guest.hello("Guest")
	guest.send(TypeJoin, JoinData{Code: decodeCode(t, h)})
	guest.await(EventLobby)
	host.await(EventPlayerJoined)

	guest.send(TypeProfile, ProfileData{Colour: "#3B6FC4"})
	updated := decode[PlayerData](t, host.await(EventPlayerUpdated))
	if updated.Colour != "#3b6fc4" {
		t.Errorf("broadcast colour = %q, want the new one", updated.Colour)
	}
}

func TestAProfileChangeOutsideALobbyIsAccepted(t *testing.T) {
	h := newHarness(t)
	who := h.dial(t)
	who.hello("Nobody")

	who.send(TypeProfile, ProfileData{Colour: "#4e8c3f"})
	who.send(TypePing, PingData{ClientTimeMS: 1})
	who.await(EventPong)
}
