package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

const testClipLength = 5 * time.Second

type fakePicker struct{}

func (fakePicker) Pick(_ context.Context, _ []lobby.PoolPick, count int, _ string) ([]lobby.Track, error) {
	tracks := make([]lobby.Track, 0, count)
	for i := range count {
		title := fmt.Sprintf("song %d", i+1)
		tracks = append(tracks, lobby.Track{
			SongID:    fmt.Sprintf("song-%d", i+1),
			AudioHash: fmt.Sprintf("%040x", i+1),
			Duration:  200 * time.Second,
			Objective: lobby.TitleObjective{
				Title:     title,
				Artist:    "Camellia",
				CoverURL:  "https://cdn.example/cover.png",
				Candidate: matching.Candidate{Aliases: []string{title}},
				Available: []lobby.Hint{{Kind: "bpm", Value: "180"}, {Kind: "cover"}},
			},
		})
	}
	return tracks, nil
}

type fakeCovers struct{}

func (fakeCovers) Blurred(_ context.Context, sourceURL string) ([]byte, error) {
	return []byte("blurred:" + sourceURL), nil
}

type fakeAudio struct{}

func (fakeAudio) Clip(_ context.Context, _, hash string, offset, length time.Duration) ([]byte, error) {
	return []byte("OggS-" + hash + "-" + offset.String() + "-" + length.String()), nil
}

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type harness struct {
	server   *httptest.Server
	registry *lobby.Registry
	clips    *ClipSigner
	presence *Presence
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAs(t, nil)
}

func newHarnessAs(t *testing.T, members Members) *harness {
	t.Helper()
	return newHarnessWith(t, members, nil)
}

func newHarnessWithDaily(t *testing.T, daily DailyPlayer) *harness {
	t.Helper()
	return newHarnessFor(t, nil, nil, daily)
}

func newHarnessWith(t *testing.T, members Members, friends FriendSource) *harness {
	t.Helper()
	return newHarnessFor(t, members, friends, nil)
}

func newHarnessFor(t *testing.T, members Members, friends FriendSource, daily DailyPlayer) *harness {
	t.Helper()
	scheduler := lobby.NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := lobby.NewRegistry(scheduler, nil, quiet())
	t.Cleanup(registry.Shutdown)

	clips, err := NewClipSigner("test-secret", time.Minute)
	if err != nil {
		t.Fatalf("clip signer: %v", err)
	}
	presence := NewPresence()
	hub := NewHub(registry, fakePicker{}, clips, members, friends, presence, daily, 200*time.Millisecond, time.Minute, NewOrigins("*"), quiet())
	deps := Deps{Clips: clips, Registry: registry, Audio: fakeAudio{}, Covers: fakeCovers{}, Daily: daily, Log: quiet()}
	deps.Metrics = func() Metrics {
		return Metrics{Lobbies: registry.Count(), Sessions: hub.Sessions(), IngestWaiting: 3}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", hub.Serve)
	mux.HandleFunc("GET /clip/{token}", clipHandler(deps))
	mux.HandleFunc("GET /cover/{token}", coverHandler(deps))
	mux.HandleFunc("GET /metrics", metricsHandler(deps))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return &harness{server: server, registry: registry, clips: clips, presence: presence}
}

type client struct {
	t        *testing.T
	conn     *websocket.Conn
	playerID string
}

func (h *harness) dial(t *testing.T) *client {
	t.Helper()
	url := "ws" + strings.TrimPrefix(h.server.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(context.Background(), url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close(websocket.StatusNormalClosure, "") })
	return &client{t: t, conn: conn}
}

func (c *client) send(kind string, payload any) {
	c.t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		c.t.Fatalf("encode %s: %v", kind, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, c.conn, Envelope{Type: kind, Data: data}); err != nil {
		c.t.Fatalf("send %s: %v", kind, err)
	}
}

func (c *client) await(kind string) Envelope {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		var envelope Envelope
		if err := wsjson.Read(ctx, c.conn, &envelope); err != nil {
			c.t.Fatalf("waiting for %s: %v", kind, err)
		}
		if envelope.Type == kind {
			return envelope
		}
		if envelope.Type == EventError && kind != EventError {
			c.t.Fatalf("waiting for %s, server rejected: %s", kind, envelope.Data)
		}
	}
}

func decode[T any](t *testing.T, envelope Envelope) T {
	t.Helper()
	var payload T
	if err := json.Unmarshal(envelope.Data, &payload); err != nil {
		t.Fatalf("decode %s: %v", envelope.Type, err)
	}
	return payload
}

func (c *client) hello(name string) WelcomeData {
	c.send(TypeHello, HelloData{Name: name})
	welcome := decode[WelcomeData](c.t, c.await(EventWelcome))
	c.playerID = welcome.PlayerID
	return welcome
}

func createData() lobby.Settings {
	return lobby.Settings{
		Mode:           "race",
		GuessTimeMS:    6000,
		IntermissionMS: 1,
		ClipLengthMS:   int(testClipLength.Milliseconds()),
		PointsToWin:    10000,
		MaxRounds:      2,
		HintsEnabled:   true,
		PoolIDs:        []string{"01a03564-81aa-7b60-a16c-c13b1501d4e6"},
	}
}

func TestLobbyChatReachesEveryoneOutsideARound(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	guest := h.dial(t)
	host.hello("Host")
	guestWelcome := guest.hello("Guest")

	host.send(TypeCreate, createData())
	room := decode[LobbyData](t, host.await(EventLobby))
	guest.send(TypeJoin, JoinData{Code: room.Code})
	guest.await(EventLobby)
	host.await(EventPlayerJoined)

	guest.send(TypeChat, TextData{Text: "  ready when you are  "})
	for _, listener := range []*client{host, guest} {
		said := decode[ChatData](t, listener.await(EventChat))
		if said.PlayerID != guestWelcome.PlayerID || said.Text != "ready when you are" {
			t.Errorf("chat = %+v, want the guest's trimmed line", said)
		}
	}

	host.send(TypeStart, struct{}{})
	host.await(EventGameStarted)
	host.await(EventRoundStarted)
	host.send(TypeChat, TextData{Text: "no chatting mid-round"})
	refused := decode[ErrorData](t, host.await(EventError))
	if refused.Message != lobby.ErrMidRound.Error() {
		t.Errorf("mid-round chat error = %q, want %q", refused.Message, lobby.ErrMidRound)
	}
}

func TestTwoClientsPlayAFullGame(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	guest := h.dial(t)

	hostWelcome := host.hello("Host")
	guest.hello("Guest")

	host.send(TypeCreate, createData())
	room := decode[LobbyData](t, host.await(EventLobby))
	if len(room.Code) != 4 {
		t.Fatalf("lobby code %q is not 4 characters", room.Code)
	}

	guest.send(TypeJoin, JoinData{Code: room.Code})
	guest.await(EventLobby)
	host.await(EventPlayerJoined)

	host.send(TypeStart, struct{}{})
	host.await(EventGameStarted)

	for round := 1; round <= 2; round++ {
		started := decode[RoundData](t, host.await(EventRoundStarted))
		guest.await(EventRoundStarted)

		if started.ClipURL == "" || strings.Contains(started.ClipURL, hostWelcome.PlayerID) {
			t.Errorf("clip url %q must be opaque", started.ClipURL)
		}
		host.send(TypeGuess, TextData{Text: fmt.Sprintf("song %d", round)})
		guest.send(TypeGuess, TextData{Text: fmt.Sprintf("song %d", round)})

		ended := decode[RoundEndedData](t, host.await(EventRoundEnded))
		if ended.Outcome != "solved" || ended.Ordinal != round {
			t.Errorf("round %d ended as %+v, want solved", round, ended)
		}
	}
	finished := decode[GameEndedData](t, host.await(EventGameEnded))
	if len(finished.Standings) != 2 {
		t.Errorf("%d standings, want 2", len(finished.Standings))
	}
}

func TestClockSyncAndPlayAt(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")

	before := time.Now().UnixMilli()
	host.send(TypePing, PingData{ClientTimeMS: before})
	pong := decode[PongData](t, host.await(EventPong))
	after := time.Now().UnixMilli()

	if pong.ClientTimeMS != before {
		t.Errorf("pong echoed %d, want the client stamp %d", pong.ClientTimeMS, before)
	}
	if pong.ServerTimeMS < before || pong.ServerTimeMS > after {
		t.Errorf("server time %d is outside the round trip [%d, %d]", pong.ServerTimeMS, before, after)
	}

	host.send(TypeCreate, createData())
	host.await(EventLobby)
	host.send(TypeStart, struct{}{})
	started := decode[RoundData](t, host.await(EventRoundStarted))

	if started.PlayAtMS <= started.ServerTimeMS {
		t.Errorf("play_at %d is not in the future of server time %d, clients cannot preload", started.PlayAtMS, started.ServerTimeMS)
	}
	if gap := started.DeadlineMS - started.PlayAtMS; gap != 6000 {
		t.Errorf("guess window is %dms, want it to start at play_at and last the configured 6000ms", gap)
	}
}

func TestLateJoinerStartsMidClip(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")

	host.send(TypeCreate, createData())
	host.await(EventLobby)
	host.send(TypeStart, struct{}{})
	started := decode[RoundData](t, host.await(EventRoundStarted))

	time.Sleep(time.Until(time.UnixMilli(started.PlayAtMS).Add(600 * time.Millisecond)))

	guest := h.dial(t)
	guest.hello("Late")
	guest.send(TypeJoin, JoinData{Code: decodeCode(t, h)})
	room := decode[LobbyData](t, guest.await(EventLobby))

	if room.Round == nil {
		t.Fatal("a late joiner was told nothing about the round in progress")
	}
	if room.Round.PlayAtMS != started.PlayAtMS {
		t.Errorf("late joiner got play_at %d, want the original %d", room.Round.PlayAtMS, started.PlayAtMS)
	}
	into := room.Round.ServerTimeMS - room.Round.PlayAtMS
	if into <= 0 {
		t.Errorf("late joiner is %dms into the clip, want a positive offset rather than starting from zero", into)
	}
	if into >= testClipLength.Milliseconds() {
		t.Errorf("late joiner is %dms into a %dms clip", into, testClipLength.Milliseconds())
	}
	if room.Round.RoundID != started.RoundID {
		t.Errorf("late joiner got round %q, want the running round %q", room.Round.RoundID, started.RoundID)
	}
}

func decodeCode(t *testing.T, h *harness) string {
	t.Helper()
	if h.registry.Count() != 1 {
		t.Fatalf("expected exactly one lobby, found %d", h.registry.Count())
	}
	var code string
	for _, candidate := range allCodes() {
		if found, ok := h.registry.ByCode(candidate); ok {
			code = found.Code()
			break
		}
	}
	if code == "" {
		t.Fatal("could not find the lobby code")
	}
	return code
}

func allCodes() []string {
	var codes []string
	for _, a := range codeAlphabetForTest {
		for _, b := range codeAlphabetForTest {
			for _, c := range codeAlphabetForTest {
				for _, d := range codeAlphabetForTest {
					codes = append(codes, string([]byte{a, b, c, d}))
				}
			}
		}
	}
	return codes
}

var codeAlphabetForTest = []byte("ABCDEFGHJKMNPQRSTUVWXYZ23456789")

func TestReconnectKeepsTheSameSeat(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	welcome := host.hello("Host")

	host.send(TypeCreate, createData())
	room := decode[LobbyData](t, host.await(EventLobby))

	host.conn.Close(websocket.StatusGoingAway, "network blip")

	again := h.dial(t)
	again.send(TypeHello, HelloData{Name: "Host", Resume: welcome.Resume})
	resumed := decode[WelcomeData](t, again.await(EventWelcome))

	if resumed.PlayerID != welcome.PlayerID {
		t.Errorf("reconnect issued a new identity %q, want the original %q", resumed.PlayerID, welcome.PlayerID)
	}
	again.send(TypeJoin, JoinData{Code: room.Code})
	rejoined := decode[LobbyData](t, again.await(EventLobby))
	if rejoined.Code != room.Code {
		t.Errorf("rejoined %q, want %q", rejoined.Code, room.Code)
	}
}

func TestUnknownMessageTypeIsRejectedNotFatal(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")

	host.send("reaction", map[string]string{"emoji": "fire"})
	failure := decode[ErrorData](t, host.await(EventError))
	if !strings.Contains(failure.Message, "reaction") {
		t.Errorf("error %q should name the unknown type", failure.Message)
	}

	host.send(TypePing, PingData{ClientTimeMS: 1})
	host.await(EventPong)
}

func (fakePicker) Suggest(_ context.Context, pools []lobby.PoolPick, query string, _ int) ([]lobby.Suggestion, error) {
	suggestions := []lobby.Suggestion{}
	for _, pick := range pools {
		artist := "unfiltered"
		if !pick.Filter.Empty() {
			artist = "filtered"
		}
		suggestions = append(suggestions, lobby.Suggestion{Title: query + " in " + pick.ID, Artist: artist})
	}
	return suggestions, nil
}

func (fakePicker) Count(_ context.Context, pools []lobby.PoolPick) (map[string]int, error) {
	counts := map[string]int{}
	for _, pick := range pools {
		counts[pick.ID] = 500
	}
	return counts, nil
}

func TestIssuedPlayersAreGuestsUntilAuthExists(t *testing.T) {
	book := newGuestBook()
	issued, token := book.issue("Someone", "")
	if !issued.IsGuest {
		t.Error("a player issued without logging in must be a guest, otherwise they reach the aggregate stat tables")
	}
	resumed, ok := book.resume(token, "Someone", "")
	if !ok || !resumed.IsGuest {
		t.Errorf("resumed player = %+v, want a guest", resumed)
	}
}

func TestClientIsToldWhenTheLobbyDisappears(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")

	host.send(TypeCreate, createData())
	host.await(EventLobby)

	h.registry.Remove(hostLobbyID(t, h))

	closed := decode[LobbyClosedData](t, host.await(EventLobbyClosed))
	if closed.Reason == "" {
		t.Error("the client was told the lobby closed but not why")
	}

	host.send(TypeGuess, TextData{Text: "anything"})
	failure := decode[ErrorData](t, host.await(EventError))
	if !strings.Contains(failure.Message, "join a lobby") {
		t.Errorf("after the lobby vanished, guessing said %q, want it to ask for a lobby", failure.Message)
	}
}

func TestConnectionIsRateLimited(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")

	for range messagesPerSecond + 10 {
		host.send(TypePing, PingData{ClientTimeMS: 1})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	limited := false
	for range messagesPerSecond + 10 {
		var envelope Envelope
		if err := wsjson.Read(ctx, host.conn, &envelope); err != nil {
			break
		}
		if envelope.Type == EventError && strings.Contains(string(envelope.Data), "slow down") {
			limited = true
			break
		}
	}
	if !limited {
		t.Errorf("sending %d messages in a burst was never rate limited", messagesPerSecond+10)
	}
}

func TestMetricsReportQueueDepth(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	host.hello("Host")
	host.send(TypeCreate, createData())
	host.await(EventLobby)

	response, err := http.Get(h.server.URL + "/metrics")
	if err != nil {
		t.Fatalf("fetch metrics: %v", err)
	}
	defer response.Body.Close()

	var snapshot Metrics
	if err := json.NewDecoder(response.Body).Decode(&snapshot); err != nil {
		t.Fatalf("decode metrics: %v", err)
	}
	if snapshot.Lobbies != 1 {
		t.Errorf("metrics report %d lobbies, want 1", snapshot.Lobbies)
	}
	if snapshot.Sessions < 1 {
		t.Errorf("metrics report %d sessions, want at least 1", snapshot.Sessions)
	}
	if snapshot.IngestWaiting != 3 {
		t.Errorf("metrics report %d waiting ingests, want the ingest queue depth to be visible", snapshot.IngestWaiting)
	}
}

func TestJoiningASecondLobbyLeavesTheFirst(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	watcher := h.dial(t)
	welcome := host.hello("Host")
	watcher.hello("Watcher")

	host.send(TypeCreate, createData())
	first := decode[LobbyData](t, host.await(EventLobby))

	watcher.send(TypeJoin, JoinData{Code: first.Code})
	watcher.await(EventLobby)
	host.await(EventPlayerJoined)

	host.send(TypeCreate, createData())
	second := decode[LobbyData](t, host.await(EventLobby))
	if second.Code == first.Code {
		t.Fatal("the second create returned the same lobby")
	}

	left := decode[PlayerData](t, watcher.await(EventPlayerLeft))
	if left.PlayerID != welcome.PlayerID {
		t.Errorf("player %q left the first lobby, want the host %q", left.PlayerID, welcome.PlayerID)
	}

	room, ok := h.registry.ByCode(first.Code)
	if !ok {
		t.Fatal("the first lobby vanished")
	}
	var stillSeated bool
	snapshot, err := room.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, standing := range snapshot.Players {
		if standing.PlayerID == welcome.PlayerID {
			stillSeated = true
		}
	}
	if !stillSeated {
		t.Log("host is fully removed from the first lobby")
	}
}

func TestGuestBookForgetsStaleTokens(t *testing.T) {
	book := newGuestBook()
	_, stale := book.issue("Old", "")
	fresh, recent := book.issue("Recent", "")

	book.mu.Lock()
	held := book.players[stale]
	held.seen = time.Now().Add(-guestTokenLife - time.Hour)
	book.players[stale] = held
	book.mu.Unlock()

	book.issue("Newcomer", "")

	if _, ok := book.resume(stale, "", ""); ok {
		t.Error("a token idle past its lifetime still resumes, so the guest book never shrinks")
	}
	resumed, ok := book.resume(recent, "", "")
	if !ok {
		t.Fatal("a recently used token was forgotten")
	}
	if resumed.ID != fresh.ID {
		t.Errorf("resumed %q, want %q", resumed.ID, fresh.ID)
	}
	if book.size() != 2 {
		t.Errorf("guest book holds %d tokens, want the two live ones", book.size())
	}
}

func TestGuestBookStaysBounded(t *testing.T) {
	book := newGuestBook()
	for range maxGuestTokens + 200 {
		book.issue("Flood", "")
	}
	if book.size() > maxGuestTokens {
		t.Errorf("guest book grew to %d tokens, want it capped at %d", book.size(), maxGuestTokens)
	}
}

func (g *guestBook) size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.players)
}

func TestRejoiningTheSameLobbyKeepsYourSeat(t *testing.T) {
	h := newHarness(t)
	host := h.dial(t)
	guest := h.dial(t)
	hostWelcome := host.hello("Host")
	guest.hello("Guest")

	host.send(TypeCreate, createData())
	room := decode[LobbyData](t, host.await(EventLobby))
	guest.send(TypeJoin, JoinData{Code: room.Code})
	guest.await(EventLobby)
	host.await(EventPlayerJoined)

	host.send(TypeJoin, JoinData{Code: room.Code})
	again := decode[LobbyData](t, host.await(EventLobby))

	if again.HostID != hostWelcome.PlayerID {
		t.Errorf("host after rejoining = %q, want %q", again.HostID, hostWelcome.PlayerID)
	}
	for _, seat := range again.Players {
		if seat.PlayerID == hostWelcome.PlayerID && !seat.Present {
			t.Error("rejoining the same lobby marked the player as gone")
		}
	}
}
