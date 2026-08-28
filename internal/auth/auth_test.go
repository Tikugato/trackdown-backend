package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/avatars"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	returnURL      = "https://trackdown.test/"
	callbackURL    = "https://api.trackdown.test/auth/discord/callback"
	otherReturnURL = "https://pablorv.test/"
	otherCallback  = "https://api.pablorv.test/auth/discord/callback"
)

type seatedEverywhere struct{}

func (seatedEverywhere) SeatedAnywhere(_ context.Context, _ string) bool { return true }

func quiet() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type fakeDiscordServer struct {
	*httptest.Server
	redirect string
}

func fakeDiscord(t *testing.T, user discordUser) *fakeDiscordServer {
	t.Helper()
	discord := &fakeDiscordServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		discord.redirect = r.FormValue("redirect_uri")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("GET /me", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(user)
	})
	discord.Server = httptest.NewServer(mux)
	t.Cleanup(discord.Close)
	return discord
}

func newAuth(t *testing.T, pool *pgxpool.Pool, seats Seating, user discordUser) *Auth {
	t.Helper()
	return newAuthWith(t, pool, seats, user, fakeMirror{})
}

type fakeMirror struct {
	fails bool
}

func (m fakeMirror) Ingest(_ context.Context, discordUserID, avatarHash string) (avatars.Mirrored, error) {
	if m.fails {
		return avatars.Mirrored{}, errors.New("discord cdn is down")
	}
	sum := sha256.Sum256([]byte(discordUserID + avatarHash))
	return avatars.Mirrored{Key: hex.EncodeToString(sum[:]), Bytes: 1024, Width: 128}, nil
}

func newAuthWith(t *testing.T, pool *pgxpool.Pool, seats Seating, user discordUser, mirrorer Mirrorer) *Auth {
	t.Helper()
	discord := fakeDiscord(t, user)
	made, err := New(Config{
		ClientID:     "client",
		ClientSecret: "secret",
		RedirectURLs: []string{callbackURL},
		ReturnURLs:   []string{returnURL},
		SessionLife:  time.Hour,
	}, pool, seats, mirrorer, quiet())
	if err != nil {
		t.Fatalf("build auth: %v", err)
	}
	made.oauth.Endpoint.TokenURL = discord.URL + "/token"
	made.userURL = discord.URL + "/me"
	return made
}

func logIn(t *testing.T, service *Auth, state, sent string) *http.Response {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/auth/discord/callback?code=abc&state="+url.QueryEscape(sent), nil)
	if state != "" {
		request.AddCookie(&http.Cookie{Name: stateCookie, Value: state})
	}
	recorder := httptest.NewRecorder()
	service.callback(recorder, request)
	return recorder.Result()
}

func sessionCookieOf(response *http.Response) string {
	for _, cookie := range response.Cookies() {
		if cookie.Name == sessionCookie && cookie.Value != "" {
			return cookie.Value
		}
	}
	return ""
}

func signedIn(t *testing.T, service *Auth, token string) (lobby.Player, error) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	if token != "" {
		request.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	return service.Principal(request)
}

func TestAMismatchedStateIsRejected(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "1", Username: "someone"})

	response := logIn(t, service, "the-real-state", "an-attacker-state")
	if token := sessionCookieOf(response); token != "" {
		t.Fatal("a callback with the wrong state handed out a session")
	}
	if got := response.Header.Get("Location"); !strings.Contains(got, "login=failed") {
		t.Errorf("redirected to %q, want the return url with login=failed", got)
	}
}

func TestACallbackWithNoStateCookieIsRejected(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "1", Username: "someone"})

	if token := sessionCookieOf(logIn(t, service, "", "anything")); token != "" {
		t.Fatal("a callback with no state cookie handed out a session")
	}
}

func TestTheSameDiscordAccountKeepsOnePlayerID(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "77", Username: "tikugato", GlobalName: "Tikugato"})

	first := sessionCookieOf(logIn(t, service, "state", "state"))
	second := sessionCookieOf(logIn(t, service, "state", "state"))
	if first == "" || second == "" {
		t.Fatal("a valid callback did not hand out a session")
	}
	if first == second {
		t.Error("logging in twice reused the same session token")
	}

	one, err := signedIn(t, service, first)
	if err != nil {
		t.Fatalf("first session: %v", err)
	}
	two, err := signedIn(t, service, second)
	if err != nil {
		t.Fatalf("second session: %v", err)
	}
	if one.ID != two.ID {
		t.Errorf("player id = %q then %q, want one stable id or player_stat fragments", one.ID, two.ID)
	}
	if one.Name != "Tikugato" {
		t.Errorf("name = %q, want the discord global name", one.Name)
	}
	if one.IsGuest {
		t.Error("a signed in player is still marked a guest, so they would be dropped from aggregate stats")
	}
}

func TestOnlyTheTokenHashIsStored(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "88", Username: "someone"})

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	var stored string
	if err := pool.QueryRow(context.Background(), `SELECT token_hash FROM player_session`).Scan(&stored); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if stored == token {
		t.Fatal("the raw session token was written to the database")
	}
	if stored != hashToken(token) {
		t.Errorf("token_hash = %q, want the sha-256 of the cookie", stored)
	}
}

func TestAnExpiredSessionIsRejected(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "99", Username: "someone"})

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	if _, err := signedIn(t, service, token); err != nil {
		t.Fatalf("a fresh session was refused: %v", err)
	}
	_, err := pool.Exec(context.Background(), `UPDATE player_session SET expires_at = now() - interval '1 second'`)
	if err != nil {
		t.Fatalf("age the session: %v", err)
	}
	if _, err := signedIn(t, service, token); err == nil {
		t.Error("an expired session still resolved to a player")
	}
}

func TestLoggingOutRevokesTheSession(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "111", Username: "someone"})

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	request := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	request.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	service.logout(httptest.NewRecorder(), request)

	if _, err := signedIn(t, service, token); err == nil {
		t.Error("a revoked session still resolved to a player")
	}
}

func TestAGuestRowNeverResolvesToAMember(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "222", Username: "someone"})

	ctx := context.Background()
	guestID := db.NewID()
	_, err := pool.Exec(ctx, `INSERT INTO player (id, display_name, is_guest) VALUES ($1, 'Guest', true)`, guestID)
	if err != nil {
		t.Fatalf("seed guest: %v", err)
	}
	token := "handmade-token"
	_, err = pool.Exec(ctx, `
		INSERT INTO player_session (id, player_id, token_hash, expires_at)
		VALUES ($1, $2, $3, now() + interval '1 hour')`, db.NewID(), guestID, hashToken(token))
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := signedIn(t, service, token); err == nil {
		t.Error("a session pointing at a guest row resolved to a member")
	}
}

func TestLoginIsRefusedWhileSeatedInALobby(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, seatedEverywhere{}, discordUser{ID: "333", Username: "someone"})

	request := httptest.NewRequest(http.MethodGet, "/auth/discord/login?player="+db.NewID(), nil)
	recorder := httptest.NewRecorder()
	service.login(recorder, request)

	response := recorder.Result()
	if got := response.Header.Get("Location"); !strings.Contains(got, "login=in_lobby") {
		t.Errorf("redirected to %q, want the return url with login=in_lobby", got)
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == stateCookie && cookie.Value != "" {
			t.Error("a refused login still started an oauth flow")
		}
	}
}

func TestLoginStartsTheFlowWhenNotSeated(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "444", Username: "someone"})

	request := httptest.NewRequest(http.MethodGet, "/auth/discord/login", nil)
	recorder := httptest.NewRecorder()
	service.login(recorder, request)

	response := recorder.Result()
	target, err := url.Parse(response.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse authorize url: %v", err)
	}
	if target.Query().Get("scope") != "identify" {
		t.Errorf("scope = %q, want identify and nothing else", target.Query().Get("scope"))
	}
	var state string
	for _, cookie := range response.Cookies() {
		if cookie.Name != stateCookie {
			continue
		}
		state = cookie.Value
		if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
			t.Errorf("state cookie = %+v, want HttpOnly and SameSite=Lax", cookie)
		}
		if cookie.Path != "/" {
			t.Errorf("state cookie path = %q, want / so it survives the api being mounted under a prefix", cookie.Path)
		}
	}
	if state == "" || state != target.Query().Get("state") {
		t.Errorf("state cookie %q does not match the state sent to discord %q", state, target.Query().Get("state"))
	}
}

func TestTheSessionCookieIsLockedDown(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "555", Username: "someone"})
	service.cfg.Secure = true

	for _, cookie := range logIn(t, service, "state", "state").Cookies() {
		if cookie.Name != sessionCookie {
			continue
		}
		if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteNoneMode || cookie.Path != "/" {
			t.Errorf("session cookie = %+v, want HttpOnly, Secure, SameSite=None and Path=/", cookie)
		}
	}
}

type countingMirror struct {
	calls *int
}

func (m countingMirror) Ingest(_ context.Context, discordUserID, avatarHash string) (avatars.Mirrored, error) {
	*m.calls++
	sum := sha256.Sum256([]byte(discordUserID + avatarHash))
	return avatars.Mirrored{Key: hex.EncodeToString(sum[:]), Bytes: 1024, Width: 128}, nil
}

func TestTheAvatarIsMirroredAtLoginAndReachesThePlayer(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	who := discordUser{ID: "600", Username: "someone", Avatar: "abc123"}
	service := newAuth(t, pool, nil, who)

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	player, err := signedIn(t, service, token)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if player.Avatar == "" {
		t.Fatal("a member with a discord avatar resolved with no avatar key")
	}

	var kind, cdnPath, mime string
	var mirroredAt *time.Time
	err = pool.QueryRow(context.Background(), `
		SELECT a.kind, a.cdn_path, a.mime_type, a.mirrored_at
		FROM player p JOIN asset a ON a.id = p.avatar_asset_id WHERE p.id = $1`, player.ID).
		Scan(&kind, &cdnPath, &mime, &mirroredAt)
	if err != nil {
		t.Fatalf("read avatar asset: %v", err)
	}
	if kind != "avatar" || cdnPath != player.Avatar || mime != avatars.ContentType || mirroredAt == nil {
		t.Errorf("asset row = kind %q path %q mime %q mirrored %v, want a mirrored avatar", kind, cdnPath, mime, mirroredAt)
	}
}

func TestAnUnchangedAvatarIsNotFetchedAgain(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	calls := 0
	who := discordUser{ID: "601", Username: "someone", Avatar: "steady"}
	service := newAuthWith(t, pool, nil, who, countingMirror{calls: &calls})

	logIn(t, service, "state", "state")
	logIn(t, service, "state", "state")
	logIn(t, service, "state", "state")
	if calls != 1 {
		t.Errorf("discord cdn was hit %d times across three logins, want 1", calls)
	}
}

func TestTwoPlayersSharingAnAvatarStoreItOnce(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	shared := avatars.Mirrored{Key: strings.Repeat("a", 64), Bytes: 512, Width: 128}
	ctx := context.Background()

	for _, id := range []string{"701", "702"} {
		service := newAuthWith(t, pool, nil, discordUser{ID: id, Username: "p" + id, Avatar: "same"}, fixedMirror{out: shared})
		if token := sessionCookieOf(logIn(t, service, "state", "state")); token == "" {
			t.Fatalf("player %s could not log in", id)
		}
	}
	var assets, players int
	err := pool.QueryRow(ctx, `SELECT count(*) FROM asset WHERE kind = 'avatar'`).Scan(&assets)
	if err != nil {
		t.Fatalf("count assets: %v", err)
	}
	err = pool.QueryRow(ctx, `SELECT count(*) FROM player WHERE avatar_asset_id IS NOT NULL`).Scan(&players)
	if err != nil {
		t.Fatalf("count players: %v", err)
	}
	if assets != 1 || players != 2 {
		t.Errorf("got %d avatar assets for %d players, want 1 shared row", assets, players)
	}
}

type fixedMirror struct {
	out avatars.Mirrored
}

func (m fixedMirror) Ingest(_ context.Context, _, _ string) (avatars.Mirrored, error) {
	return m.out, nil
}

func TestLoginSurvivesAFailedAvatarFetch(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	who := discordUser{ID: "800", Username: "someone", Avatar: "abc123"}
	service := newAuthWith(t, pool, nil, who, fakeMirror{fails: true})

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	if token == "" {
		t.Fatal("a failed avatar fetch took the whole login down with it")
	}
	player, err := signedIn(t, service, token)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if player.Avatar != "" {
		t.Errorf("avatar = %q, want empty after the fetch failed", player.Avatar)
	}

	var hash *string
	err = pool.QueryRow(context.Background(), `SELECT discord_avatar_hash FROM player WHERE id = $1`, player.ID).Scan(&hash)
	if err != nil {
		t.Fatalf("read hash: %v", err)
	}
	if hash != nil {
		t.Errorf("stored hash = %q, want it left unset so the next login retries", *hash)
	}
}

func TestAMemberWithoutAnAvatarGetsNone(t *testing.T) {
	pool := dbtest.Pool(t, "auth")
	service := newAuth(t, pool, nil, discordUser{ID: "900", Username: "bare"})

	token := sessionCookieOf(logIn(t, service, "state", "state"))
	player, err := signedIn(t, service, token)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if player.Avatar != "" {
		t.Errorf("avatar = %q, want empty so the client falls back to the colour block", player.Avatar)
	}
}

func twoSiteAuth(t *testing.T) *Auth {
	t.Helper()
	made, err := New(Config{
		ClientID:     "client",
		ClientSecret: "secret",
		RedirectURLs: []string{callbackURL, otherCallback},
		ReturnURLs:   []string{returnURL, otherReturnURL},
		SessionLife:  time.Hour,
	}, nil, nil, nil, quiet())
	if err != nil {
		t.Fatalf("build auth: %v", err)
	}
	return made
}

func TestLoginRemembersWhichSiteItStartedFrom(t *testing.T) {
	service := twoSiteAuth(t)

	request := httptest.NewRequest(http.MethodGet, "/auth/discord/login?return=https://pablorv.test", nil)
	recorder := httptest.NewRecorder()
	service.login(recorder, request)

	var state string
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == stateCookie {
			state = cookie.Value
		}
	}
	if !strings.HasPrefix(state, "1.") {
		t.Fatalf("state = %q, want it to carry the index of the second return url", state)
	}

	authorize, err := url.Parse(recorder.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse authorize url: %v", err)
	}
	if got := authorize.Query().Get("redirect_uri"); got != otherCallback {
		t.Errorf("redirect_uri = %q, want the callback on the site the login started from", got)
	}

	back := httptest.NewRequest(http.MethodGet, "/auth/discord/callback", nil)
	back.AddCookie(&http.Cookie{Name: stateCookie, Value: state})
	landing := httptest.NewRecorder()
	service.bounce(landing, back, statedIndex(back), "ok")

	if got := landing.Header().Get("Location"); !strings.HasPrefix(got, "https://pablorv.test/") {
		t.Errorf("landed on %q, want the site the login started from", got)
	}
}

func TestTheTokenExchangeUsesTheCallbackOfThatSite(t *testing.T) {
	service := twoSiteAuth(t)
	discord := fakeDiscord(t, discordUser{ID: "7", Username: "someone"})
	service.oauth.Endpoint.TokenURL = discord.URL + "/token"
	service.userURL = discord.URL + "/me"

	if _, err := service.fetchUser(context.Background(), "abc", service.siteAt(1).callback); err != nil {
		t.Fatalf("fetch user: %v", err)
	}
	if discord.redirect != otherCallback {
		t.Errorf("exchange sent redirect_uri %q, want the callback of the site the login started from", discord.redirect)
	}
}

func TestAnUnlistedReturnFallsBackToTheFirstSite(t *testing.T) {
	service := twoSiteAuth(t)

	for _, raw := range []string{"", "https://evil.example", "nonsense"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/auth/discord/callback", nil)
		service.bounce(recorder, request, service.returnIndex(raw), "ok")
		if got := recorder.Header().Get("Location"); !strings.HasPrefix(got, returnURL) {
			t.Errorf("return %q landed on %q, want the first configured site", raw, got)
		}
	}
}
