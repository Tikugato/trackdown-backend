package friends

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/transport"
)

const (
	queryTimeout    = 3 * time.Second
	minSearchRunes  = 2
	maxSearchRunes  = 64
	maxSettingsBody = 1 << 10
)

type Members interface {
	Principal(r *http.Request) (lobby.Player, error)
}

type Presence interface {
	Of(ids []string) map[string]transport.Status
	Befriend(a, b string)
	Unfriend(a, b string)
	SetJoinable(playerID string, joinable bool)
}

type Friend struct {
	db.Person
	transport.Status
	LastSeen time.Time `json:"last_seen,omitzero"`
}

type Page struct {
	FriendsCanJoin bool        `json:"friends_can_join"`
	Friends        []Friend    `json:"friends"`
	Incoming       []db.Person `json:"incoming"`
	Outgoing       []db.Person `json:"outgoing"`
}

type Settings struct {
	FriendsCanJoin bool `json:"friends_can_join"`
}

type Service struct {
	pool     *pgxpool.Pool
	members  Members
	presence Presence
	log      *slog.Logger
}

func New(pool *pgxpool.Pool, members Members, presence Presence, log *slog.Logger) *Service {
	return &Service{pool: pool, members: members, presence: presence, log: log}
}

func (f *Service) FriendIDs(ctx context.Context, playerID string) ([]string, error) {
	return db.FriendIDs(ctx, f.pool, playerID)
}

func (f *Service) MarkSeen(ctx context.Context, playerID string) error {
	return db.MarkSeen(ctx, f.pool, playerID)
}

func (f *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /friends", f.page)
	mux.HandleFunc("GET /players", f.search)
	mux.HandleFunc("POST /friends/{id}", f.request)
	mux.HandleFunc("DELETE /friends/{id}", f.remove)
	mux.HandleFunc("PUT /account/settings", f.settings)
}

func (f *Service) member(w http.ResponseWriter, r *http.Request) (lobby.Player, context.Context, context.CancelFunc, bool) {
	player, err := f.members.Principal(r)
	if err != nil || player.IsGuest {
		http.Error(w, "log in with Discord first", http.StatusUnauthorized)
		return lobby.Player{}, nil, nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	return player, ctx, cancel, true
}

func (f *Service) page(w http.ResponseWriter, r *http.Request) {
	me, ctx, cancel, ok := f.member(w, r)
	if !ok {
		return
	}
	defer cancel()
	circle, err := db.FriendCircle(ctx, f.pool, me.ID)
	if err != nil {
		f.fail(ctx, w, "could not read friends", err)
		return
	}
	writeJSON(w, http.StatusOK, Page{
		FriendsCanJoin: me.FriendsCanJoin,
		Friends:        f.withPresence(circle.Friends),
		Incoming:       circle.Incoming,
		Outgoing:       circle.Outgoing,
	})
}

func (f *Service) withPresence(people []db.Person) []Friend {
	ids := make([]string, 0, len(people))
	for _, who := range people {
		ids = append(ids, who.PlayerID)
	}
	statuses := f.presence.Of(ids)
	friends := make([]Friend, 0, len(people))
	for _, who := range people {
		status := statuses[who.PlayerID]
		friend := Friend{Person: who, Status: status}
		if !status.Online {
			friend.LastSeen = who.SeenAt
		}
		friends = append(friends, friend)
	}
	return friends
}

func (f *Service) search(w http.ResponseWriter, r *http.Request) {
	me, ctx, cancel, ok := f.member(w, r)
	if !ok {
		return
	}
	defer cancel()
	wanted := strings.TrimSpace(r.URL.Query().Get("search"))
	if utf8.RuneCountInString(wanted) < minSearchRunes {
		writeJSON(w, http.StatusOK, []db.Person{})
		return
	}
	found, err := db.SearchPlayers(ctx, f.pool, me.ID, clip(wanted, maxSearchRunes))
	if err != nil {
		f.fail(ctx, w, "could not search players", err)
		return
	}
	writeJSON(w, http.StatusOK, found)
}

func (f *Service) request(w http.ResponseWriter, r *http.Request) {
	me, ctx, cancel, ok := f.member(w, r)
	if !ok {
		return
	}
	defer cancel()
	target := r.PathValue("id")
	if uuid.Validate(target) != nil || target == me.ID {
		http.Error(w, "that is not someone you can add", http.StatusBadRequest)
		return
	}
	relation, err := f.befriend(ctx, me.ID, target)
	if errors.Is(err, db.ErrNoSuchPlayer) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		f.fail(ctx, w, "could not send friend request", err)
		return
	}
	if relation == db.RelationFriend {
		f.presence.Befriend(me.ID, target)
	}
	writeJSON(w, http.StatusOK, map[string]string{"relation": relation})
}

func (f *Service) befriend(ctx context.Context, playerID, target string) (string, error) {
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	relation, err := db.RequestFriend(ctx, tx, playerID, target)
	if err != nil {
		return "", err
	}
	return relation, tx.Commit(ctx)
}

func (f *Service) remove(w http.ResponseWriter, r *http.Request) {
	me, ctx, cancel, ok := f.member(w, r)
	if !ok {
		return
	}
	defer cancel()
	target := r.PathValue("id")
	if uuid.Validate(target) != nil {
		http.NotFound(w, r)
		return
	}
	removed, err := db.RemoveFriend(ctx, f.pool, me.ID, target)
	if err != nil {
		f.fail(ctx, w, "could not remove friend", err)
		return
	}
	if removed {
		f.presence.Unfriend(me.ID, target)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (f *Service) settings(w http.ResponseWriter, r *http.Request) {
	me, ctx, cancel, ok := f.member(w, r)
	if !ok {
		return
	}
	defer cancel()
	var wanted Settings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody)).Decode(&wanted); err != nil {
		http.Error(w, "settings must be a JSON object", http.StatusBadRequest)
		return
	}
	if err := db.SetFriendsCanJoin(ctx, f.pool, me.ID, wanted.FriendsCanJoin); err != nil {
		f.fail(ctx, w, "could not save settings", err)
		return
	}
	f.presence.SetJoinable(me.ID, wanted.FriendsCanJoin)
	w.WriteHeader(http.StatusNoContent)
}

func (f *Service) fail(ctx context.Context, w http.ResponseWriter, what string, err error) {
	f.log.ErrorContext(ctx, what, "error", err)
	http.Error(w, "lookup failed", http.StatusInternalServerError)
}

func clip(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(payload)
}
