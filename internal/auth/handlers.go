package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type Account struct {
	Kind           string `json:"kind"`
	PlayerID       string `json:"player_id,omitempty"`
	Name           string `json:"name,omitempty"`
	Avatar         string `json:"avatar,omitempty"`
	FriendsCanJoin bool   `json:"friends_can_join"`
}

func (a *Auth) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/me", a.me)
	mux.HandleFunc("POST /auth/logout", a.logout)
	if !a.cfg.Enabled() {
		return
	}
	mux.HandleFunc("GET /auth/discord/login", a.login)
	mux.HandleFunc("GET /auth/discord/callback", a.callback)
}

func (a *Auth) me(w http.ResponseWriter, r *http.Request) {
	player, err := a.Principal(r)
	if err != nil {
		writeJSON(w, Account{Kind: lobby.AccountGuest})
		return
	}
	writeJSON(w, Account{Kind: player.Account(), PlayerID: player.ID, Name: player.Name, Avatar: player.Avatar, FriendsCanJoin: player.FriendsCanJoin})
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	index := a.returnIndex(r.URL.Query().Get("return"))
	if a.seated(r) {
		a.bounce(w, r, index, "in_lobby")
		return
	}
	token, err := newToken()
	if err != nil {
		a.log.ErrorContext(r.Context(), "could not start a login", "error", err)
		a.bounce(w, r, index, "failed")
		return
	}
	state := strconv.Itoa(index) + "." + token
	http.SetCookie(w, a.cookie(stateCookie, state, stateLife))
	http.Redirect(w, r, a.authorizeURL(state, a.siteAt(index).callback), http.StatusFound)
}

func (a *Auth) callback(w http.ResponseWriter, r *http.Request) {
	index := statedIndex(r)
	http.SetCookie(w, a.clear(stateCookie))
	player, token, err := a.completeLogin(r, index)
	if err != nil {
		a.log.WarnContext(r.Context(), "discord login failed", "error", err)
		a.bounce(w, r, index, "failed")
		return
	}
	http.SetCookie(w, a.cookie(sessionCookie, token, a.cfg.SessionLife))
	a.log.InfoContext(r.Context(), "player signed in", "player", player.ID)
	a.bounce(w, r, index, "ok")
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookie); err == nil && cookie.Value != "" {
		ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
		defer cancel()
		if err := a.people.closeSession(ctx, hashToken(cookie.Value)); err != nil {
			a.log.ErrorContext(ctx, "could not revoke a session", "error", err)
		}
	}
	http.SetCookie(w, a.clear(sessionCookie))
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) completeLogin(r *http.Request, index int) (lobby.Player, string, error) {
	if err := matchState(r); err != nil {
		return lobby.Player{}, "", err
	}
	ctx, cancel := context.WithTimeout(r.Context(), upstreamTimeout)
	defer cancel()

	who, err := a.fetchUser(ctx, r.URL.Query().Get("code"), a.siteAt(index).callback)
	if err != nil {
		return lobby.Player{}, "", err
	}
	found, err := a.people.upsertMember(ctx, who)
	if err != nil {
		return lobby.Player{}, "", err
	}
	player := found.player
	player.Avatar = a.mirrorAvatar(ctx, who, found)

	token, err := a.startSession(ctx, player.ID, r.UserAgent())
	return player, token, err
}

func (a *Auth) mirrorAvatar(ctx context.Context, who discordUser, found stored) string {
	if a.avatars == nil || who.Avatar == "" {
		return ""
	}
	if who.Avatar == found.avatarHash && found.mirrored {
		return a.people.avatarKey(ctx, found.player.ID)
	}
	mirrored, err := a.avatars.Ingest(ctx, who.ID, who.Avatar)
	if err != nil {
		a.log.WarnContext(ctx, "could not mirror discord avatar", "player", found.player.ID, "error", err)
		return a.people.avatarKey(ctx, found.player.ID)
	}
	key, err := a.people.linkAvatar(ctx, found.player.ID, who.Avatar, mirrored)
	if err != nil {
		a.log.ErrorContext(ctx, "could not link discord avatar", "player", found.player.ID, "error", err)
		return ""
	}
	return key
}

func (a *Auth) startSession(ctx context.Context, playerID, agent string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(a.cfg.SessionLife)
	if err := a.people.openSession(ctx, playerID, hashToken(token), agent, expires); err != nil {
		return "", err
	}
	return token, nil
}

func (a *Auth) seated(r *http.Request) bool {
	playerID := r.URL.Query().Get("player")
	if playerID == "" || a.seats == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	return a.seats.SeatedAnywhere(ctx, playerID)
}

func (a *Auth) bounce(w http.ResponseWriter, r *http.Request, index int, outcome string) {
	target := *a.siteAt(index).landing
	query := target.Query()
	query.Set("login", outcome)
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (a *Auth) siteAt(index int) site {
	if index < 0 || index >= len(a.sites) {
		return a.sites[0]
	}
	return a.sites[index]
}

func (a *Auth) returnIndex(raw string) int {
	parsed, err := url.Parse(raw)
	if raw == "" || err != nil || parsed.Host == "" {
		return 0
	}
	for i, target := range a.sites {
		if strings.EqualFold(target.landing.Scheme, parsed.Scheme) && strings.EqualFold(target.landing.Host, parsed.Host) {
			return i
		}
	}
	return 0
}

func statedIndex(r *http.Request) int {
	cookie, err := r.Cookie(stateCookie)
	if err != nil {
		return 0
	}
	prefix, _, found := strings.Cut(cookie.Value, ".")
	if !found {
		return 0
	}
	index, err := strconv.Atoi(prefix)
	if err != nil {
		return 0
	}
	return index
}

func matchState(r *http.Request) error {
	cookie, err := r.Cookie(stateCookie)
	if err != nil || cookie.Value == "" {
		return ErrBadState
	}
	sent := r.URL.Query().Get("state")
	if subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(sent)) != 1 {
		return ErrBadState
	}
	return nil
}

func writeJSON(w http.ResponseWriter, body Account) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(body)
}
