package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	boardTimeout    = 5 * time.Second
	maxSearchLength = 64
	boardPoints     = "points"
	boardFastest    = "fastest"
	poolsKey        = "pools"
	filtersKey      = "filters"
)

var windows = map[string]string{
	"all":   "",
	"today": "day",
	"week":  "week",
	"month": "month",
	"year":  "year",
}

func boardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), boardTimeout)
		defer cancel()

		query := r.URL.Query()
		filter, err := parseFilter(query)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		filter, err = friendsFilter(r, deps, filter)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		limit, offset := page(r)
		board, err := readBoard(ctx, deps, query, filter, limit, offset)
		if errors.Is(err, errUnknownBoard) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read board", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, board)
	}
}

var (
	errUnknownBoard = errors.New("board must be points or fastest")
	errNoMember     = errors.New("log in with Discord to filter by friends")
)

func requireMember(r *http.Request, deps Deps) (lobby.Player, error) {
	if deps.Members == nil {
		return lobby.Player{}, errNoMember
	}
	me, err := deps.Members.Principal(r)
	if err != nil || me.IsGuest {
		return lobby.Player{}, errNoMember
	}
	return me, nil
}

func friendsFilter(r *http.Request, deps Deps, filter db.BoardFilter) (db.BoardFilter, error) {
	if !wantsFriends(r.URL.Query().Get("friends")) {
		return filter, nil
	}
	me, err := requireMember(r, deps)
	if err != nil {
		return filter, err
	}
	filter.FriendsOf = me.ID
	return filter, nil
}

func wantsFriends(raw string) bool {
	return raw == "1" || raw == "true"
}

func readBoard(ctx context.Context, deps Deps, query url.Values, filter db.BoardFilter, limit, offset int) (any, error) {
	switch query.Get("board") {
	case "", boardPoints:
		return db.PointsBoard(ctx, deps.Pool, filter, query.Get("sort"), limit, offset)
	case boardFastest:
		return db.FastestBoard(ctx, deps.Pool, filter, limit, offset)
	default:
		return nil, errUnknownBoard
	}
}

func profileHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), boardTimeout)
		defer cancel()

		playerID := r.PathValue("id")
		if uuid.Validate(playerID) != nil {
			http.NotFound(w, r)
			return
		}
		filter, err := parseFilter(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		profile, err := db.PlayerProfile(ctx, deps.Pool, playerID, filter)
		if errors.Is(err, db.ErrNoProfile) {
			http.NotFound(w, r)
			return
		}
		if err == nil {
			profile.Relation, err = relationTo(ctx, r, deps, playerID)
		}
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read profile", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, profile)
	}
}

func relationTo(ctx context.Context, r *http.Request, deps Deps, targetID string) (string, error) {
	if deps.Members == nil {
		return "", nil
	}
	me, err := deps.Members.Principal(r)
	if err != nil || me.IsGuest || me.ID == targetID {
		return "", nil
	}
	return db.RelationBetween(ctx, deps.Pool, me.ID, targetID)
}

func parseFilter(query url.Values) (db.BoardFilter, error) {
	since, ok := windows[valueOr(query.Get("time"), "all")]
	if !ok {
		return db.BoardFilter{}, errors.New("time must be today, week, month, year or all")
	}
	pools, err := idList(query.Get(poolsKey))
	if err != nil {
		return db.BoardFilter{}, fmt.Errorf("pools: %w", err)
	}
	song := query.Get("song")
	if song != "" && uuid.Validate(song) != nil {
		return db.BoardFilter{}, errors.New("song must be an id")
	}
	settings, err := settingsFilter(query)
	if err != nil {
		return db.BoardFilter{}, err
	}
	within := whole(query.Get("within"), 0)
	if query.Get("within") != "" && within <= 0 {
		return db.BoardFilter{}, errors.New("within must be a clip length in milliseconds")
	}
	return db.BoardFilter{
		Since:     since,
		PoolIDs:   pools,
		Settings:  settings,
		HintKinds: hintsFilter(query.Get("hints")),
		SongID:    song,
		Search:    clip(strings.TrimSpace(query.Get("search")), maxSearchLength),
		WithinMS:  within,
	}, nil
}

func idList(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	ids := strings.Split(raw, ",")
	for _, id := range ids {
		if uuid.Validate(id) != nil {
			return nil, fmt.Errorf("%q is not an id", id)
		}
	}
	return ids, nil
}

func settingsFilter(query url.Values) (json.RawMessage, error) {
	wanted := map[string]json.RawMessage{}
	for _, key := range lobby.SettingKeys() {
		raw := query.Get(key)
		if key == poolsKey || raw == "" {
			continue
		}
		if key == filtersKey {
			filters, err := poolFilters(raw)
			if err != nil {
				return nil, err
			}
			if filters != nil {
				wanted[key] = filters
			}
			continue
		}
		wanted[key] = jsonValue(raw)
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(wanted)
	if err != nil {
		return nil, fmt.Errorf("encode settings filter: %w", err)
	}
	return encoded, nil
}

func poolFilters(raw string) (json.RawMessage, error) {
	var filters map[string]lobby.PoolFilter
	if err := json.Unmarshal([]byte(raw), &filters); err != nil {
		return nil, errors.New("filters must be the settings filters object as JSON")
	}
	normalized := lobby.NormalizedFilters(filters)
	if normalized == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("encode pool filters: %w", err)
	}
	return encoded, nil
}

func jsonValue(raw string) json.RawMessage {
	if _, err := strconv.Atoi(raw); err == nil || raw == "true" || raw == "false" {
		return json.RawMessage(raw)
	}
	quoted, _ := json.Marshal(raw)
	return quoted
}

func hintsFilter(raw string) []string {
	switch raw {
	case "", "any":
		return nil
	case "none":
		return []string{}
	}
	kinds := []string{}
	for kind := range strings.SplitSeq(raw, ",") {
		if kind = strings.TrimSpace(kind); kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	slices.Sort(kinds)
	return kinds
}

func valueOr(raw, fallback string) string {
	if raw == "" {
		return fallback
	}
	return raw
}

func clip(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
