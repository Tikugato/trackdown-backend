package friends

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/transport"
)

type headerMembers map[string]lobby.Player

func (m headerMembers) Principal(r *http.Request) (lobby.Player, error) {
	if player, ok := m[r.Header.Get("X-Player")]; ok {
		return player, nil
	}
	return lobby.Player{}, errors.New("no session")
}

type recordingPresence struct {
	mu         sync.Mutex
	befriended [][2]string
	unfriended [][2]string
	joinable   map[string]bool
	standing   transport.Status
}

func (p *recordingPresence) Of(ids []string) map[string]transport.Status {
	statuses := map[string]transport.Status{}
	for _, id := range ids {
		statuses[id] = p.standing
	}
	return statuses
}

func (p *recordingPresence) Befriend(a, b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.befriended = append(p.befriended, [2]string{a, b})
}

func (p *recordingPresence) Unfriend(a, b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unfriended = append(p.unfriended, [2]string{a, b})
}

func (p *recordingPresence) SetJoinable(id string, joinable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.joinable[id] = joinable
}

type bench struct {
	t        *testing.T
	pool     *pgxpool.Pool
	server   *httptest.Server
	presence *recordingPresence
	service  *Service
	alice    lobby.Player
	bob      lobby.Player
	guest    lobby.Player
}

func seedPlayer(t *testing.T, pool *pgxpool.Pool, name string, guest bool) lobby.Player {
	t.Helper()
	player := lobby.Player{ID: db.NewID(), Name: name, IsGuest: guest}
	var discordID, username *string
	if !guest {
		discordID, username = db.Optional("discord-"+name), db.Optional(name+"#0001")
	}
	_, err := pool.Exec(context.Background(), `
		INSERT INTO player (id, display_name, discord_user_id, discord_username, is_guest)
		VALUES ($1, $2, $3, $4, $5)`, player.ID, name, discordID, username, guest)
	if err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
	return player
}

func newBench(t *testing.T) *bench {
	t.Helper()
	pool := dbtest.Pool(t, "friends")
	b := &bench{
		t:        t,
		pool:     pool,
		presence: &recordingPresence{joinable: map[string]bool{}, standing: transport.Status{Online: true, Code: "ABCD"}},
		alice:    seedPlayer(t, pool, "Alice", false),
		bob:      seedPlayer(t, pool, "Bobby", false),
		guest:    seedPlayer(t, pool, "Guest", true),
	}
	members := headerMembers{"alice": b.alice, "bob": b.bob, "guest": b.guest}
	b.service = New(pool, members, b.presence, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	b.service.Routes(mux)
	b.server = httptest.NewServer(mux)
	t.Cleanup(b.server.Close)
	return b
}

func (b *bench) call(who, method, path string, body any) (int, []byte) {
	b.t.Helper()
	var payload io.Reader
	if body != nil {
		encoded, _ := json.Marshal(body)
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, b.server.URL+path, payload)
	if err != nil {
		b.t.Fatalf("build %s %s: %v", method, path, err)
	}
	request.Header.Set("X-Player", who)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		b.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	read, _ := io.ReadAll(response.Body)
	return response.StatusCode, read
}

func (b *bench) page(who string) Page {
	b.t.Helper()
	status, body := b.call(who, http.MethodGet, "/friends", nil)
	if status != http.StatusOK {
		b.t.Fatalf("GET /friends as %s: %d %s", who, status, body)
	}
	var page Page
	if err := json.Unmarshal(body, &page); err != nil {
		b.t.Fatalf("decode friends page: %v", err)
	}
	return page
}

func TestFriendshipIsMutualAndRequestsCrossOver(t *testing.T) {
	b := newBench(t)

	status, body := b.call("alice", http.MethodPost, "/friends/"+b.bob.ID, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(db.RelationOutgoing)) {
		t.Fatalf("first request: %d %s, want an outgoing relation", status, body)
	}
	if page := b.page("alice"); len(page.Outgoing) != 1 || page.Outgoing[0].PlayerID != b.bob.ID || len(page.Friends) != 0 {
		t.Fatalf("alice's page = %+v, want bob pending outgoing", page)
	}
	if page := b.page("bob"); len(page.Incoming) != 1 || page.Incoming[0].PlayerID != b.alice.ID {
		t.Fatalf("bob's page = %+v, want alice pending incoming", page)
	}

	status, body = b.call("bob", http.MethodPost, "/friends/"+b.alice.ID, nil)
	if status != http.StatusOK || !bytes.Contains(body, []byte(db.RelationFriend)) {
		t.Fatalf("answering request: %d %s, want friend", status, body)
	}
	if len(b.presence.befriended) != 1 {
		t.Fatalf("presence heard %v, want one befriend", b.presence.befriended)
	}
	page := b.page("alice")
	if len(page.Friends) != 1 || page.Friends[0].PlayerID != b.bob.ID || !page.Friends[0].Online || page.Friends[0].Code != "ABCD" {
		t.Fatalf("alice's friends = %+v, want bob online in ABCD", page.Friends)
	}
	ids, err := b.service.FriendIDs(context.Background(), b.bob.ID)
	if err != nil || len(ids) != 1 || ids[0] != b.alice.ID {
		t.Fatalf("FriendIDs(bob) = %v, %v, want alice", ids, err)
	}

	status, _ = b.call("alice", http.MethodDelete, "/friends/"+b.bob.ID, nil)
	if status != http.StatusNoContent || len(b.presence.unfriended) != 1 {
		t.Fatalf("remove: %d, presence heard %v", status, b.presence.unfriended)
	}
	if page := b.page("bob"); len(page.Friends)+len(page.Incoming)+len(page.Outgoing) != 0 {
		t.Fatalf("bob still sees %+v after removal", page)
	}
}

func TestGuestsAreOutsideTheCircle(t *testing.T) {
	b := newBench(t)

	if status, _ := b.call("guest", http.MethodGet, "/friends", nil); status != http.StatusUnauthorized {
		t.Errorf("guest read friends with %d, want 401", status)
	}
	if status, _ := b.call("alice", http.MethodPost, "/friends/"+b.guest.ID, nil); status != http.StatusNotFound {
		t.Errorf("adding a guest returned %d, want 404", status)
	}
	if status, _ := b.call("alice", http.MethodPost, "/friends/"+b.alice.ID, nil); status != http.StatusBadRequest {
		t.Errorf("adding yourself returned %d, want 400", status)
	}

	status, body := b.call("alice", http.MethodGet, "/players?search=gue", nil)
	if status != http.StatusOK || string(bytes.TrimSpace(body)) != "[]" {
		t.Errorf("searching for a guest gave %d %s, want nothing", status, body)
	}
	status, body = b.call("alice", http.MethodGet, "/players?search=b", nil)
	if status != http.StatusOK || string(bytes.TrimSpace(body)) != "[]" {
		t.Errorf("one letter search gave %d %s, want nothing", status, body)
	}
	status, body = b.call("alice", http.MethodGet, "/players?search=BOB", nil)
	var found []db.Person
	if err := json.Unmarshal(body, &found); err != nil || status != http.StatusOK {
		t.Fatalf("search: %d %s: %v", status, body, err)
	}
	if len(found) != 1 || found[0].PlayerID != b.bob.ID || found[0].Relation != db.RelationNone {
		t.Errorf("search = %+v, want bob with no relation yet", found)
	}
}

func TestFriendsCanJoinIsSavedAndAnnounced(t *testing.T) {
	b := newBench(t)

	status, _ := b.call("alice", http.MethodPut, "/account/settings", Settings{FriendsCanJoin: true})
	if status != http.StatusNoContent {
		t.Fatalf("save settings: %d", status)
	}
	if !b.presence.joinable[b.alice.ID] {
		t.Error("presence was not told alice is joinable")
	}
	var stored bool
	if err := b.pool.QueryRow(context.Background(), `SELECT friends_can_join FROM player WHERE id = $1`, b.alice.ID).Scan(&stored); err != nil || !stored {
		t.Errorf("friends_can_join stored as %v (%v), want true", stored, err)
	}
	if status, _ := b.call("alice", http.MethodPut, "/account/settings", "nonsense"); status != http.StatusBadRequest {
		t.Errorf("bad settings body returned %d, want 400", status)
	}
}

func TestOfflineFriendsCarryLastSeen(t *testing.T) {
	b := newBench(t)
	b.call("alice", http.MethodPost, "/friends/"+b.bob.ID, nil)
	b.call("bob", http.MethodPost, "/friends/"+b.alice.ID, nil)

	if friend := b.page("alice").Friends[0]; !friend.LastSeen.IsZero() {
		t.Errorf("online friend carried last seen %v, want none", friend.LastSeen)
	}

	b.presence.standing = transport.Status{}
	if err := db.MarkSeen(context.Background(), b.pool, b.bob.ID); err != nil {
		t.Fatalf("mark seen: %v", err)
	}
	friend := b.page("alice").Friends[0]
	if friend.Online || friend.Code != "" || friend.LastSeen.IsZero() {
		t.Fatalf("offline friend = %+v, want no lobby and a last seen", friend)
	}
	if time.Since(friend.LastSeen) > time.Minute {
		t.Errorf("last seen = %v, want a fresh stamp", friend.LastSeen)
	}
}

func TestRelationBetweenSeesBothSides(t *testing.T) {
	b := newBench(t)
	ctx := context.Background()
	expect := func(from, to lobby.Player, want string) {
		t.Helper()
		got, err := db.RelationBetween(ctx, b.pool, from.ID, to.ID)
		if err != nil || got != want {
			t.Errorf("relation %s -> %s = %q (%v), want %q", from.Name, to.Name, got, err, want)
		}
	}
	expect(b.alice, b.bob, db.RelationNone)
	b.call("alice", http.MethodPost, "/friends/"+b.bob.ID, nil)
	expect(b.alice, b.bob, db.RelationOutgoing)
	expect(b.bob, b.alice, db.RelationIncoming)
	b.call("bob", http.MethodPost, "/friends/"+b.alice.ID, nil)
	expect(b.alice, b.bob, db.RelationFriend)
	expect(b.bob, b.alice, db.RelationFriend)
}
