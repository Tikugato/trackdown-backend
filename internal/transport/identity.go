package transport

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

var colourPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

const (
	guestTokenLife = 24 * time.Hour
	maxGuestTokens = 50000
	sweepEvery     = time.Minute
	evictFraction  = 10
)

type Members interface {
	Principal(r *http.Request) (lobby.Player, error)
}

type identityBook struct {
	members Members
	guests  *guestBook
}

func newIdentityBook(members Members) *identityBook {
	return &identityBook{members: members, guests: newGuestBook()}
}

func (i *identityBook) member(r *http.Request) lobby.Player {
	if i.members == nil {
		return lobby.Player{}
	}
	player, err := i.members.Principal(r)
	if err != nil {
		return lobby.Player{}
	}
	return player
}

func (i *identityBook) resolve(member lobby.Player, said HelloData) (lobby.Player, string) {
	colour := cleanColour(said.Colour)
	if member.ID != "" {
		if colour != "" {
			member.Colour = colour
		}
		return member, ""
	}
	if player, ok := i.guests.resume(said.Resume, said.Name, colour); ok {
		return player, said.Resume
	}
	return i.guests.issue(said.Name, colour)
}

func cleanColour(colour string) string {
	if !colourPattern.MatchString(colour) {
		return ""
	}
	return strings.ToLower(colour)
}

type guest struct {
	player lobby.Player
	seen   time.Time
}

type guestBook struct {
	mu      sync.Mutex
	players map[string]guest
	swept   time.Time
}

func newGuestBook() *guestBook {
	return &guestBook{players: map[string]guest{}}
}

func (g *guestBook) issue(name, colour string) (lobby.Player, string) {
	player := lobby.Player{ID: uuid.Must(uuid.NewV7()).String(), Name: name, Colour: colour, IsGuest: true}
	token := randomToken()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.forgetStale()
	g.players[token] = guest{player: player, seen: time.Now()}
	return player, token
}

func (g *guestBook) forgetStale() {
	g.expire()
	g.trim()
}

func (g *guestBook) expire() {
	if len(g.players) < maxGuestTokens && time.Since(g.swept) < sweepEvery {
		return
	}
	g.swept = time.Now()
	cutoff := time.Now().Add(-guestTokenLife)
	for token, held := range g.players {
		if held.seen.Before(cutoff) {
			delete(g.players, token)
		}
	}
}

func (g *guestBook) trim() {
	if len(g.players) < maxGuestTokens {
		return
	}
	seen := make([]time.Time, 0, len(g.players))
	for _, held := range g.players {
		seen = append(seen, held.seen)
	}
	slices.SortFunc(seen, func(a, b time.Time) int { return a.Compare(b) })
	cutoff := seen[len(seen)/evictFraction]
	for token, held := range g.players {
		if held.seen.Before(cutoff) {
			delete(g.players, token)
		}
	}
}

func (g *guestBook) resume(token, name, colour string) (lobby.Player, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	held, ok := g.players[token]
	if !ok {
		return lobby.Player{}, false
	}
	if time.Since(held.seen) > guestTokenLife {
		delete(g.players, token)
		return lobby.Player{}, false
	}
	if name != "" && name != held.player.Name {
		held.player.Name = name
	}
	if colour != "" {
		held.player.Colour = colour
	}
	held.seen = time.Now()
	g.players[token] = held
	return held.player, true
}

func randomToken() string {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return uuid.Must(uuid.NewV7()).String()
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}
