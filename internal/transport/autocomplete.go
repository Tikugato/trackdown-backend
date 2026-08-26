package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

const (
	minQueryRunes    = 3
	maxSuggestions   = 15
	lookupBudget     = 2 * time.Second
	suggestionsPer   = 20
	suggestionWindow = time.Second
)

func suggestHandler(deps Deps) http.HandlerFunc {
	suggesting := newLimiter(suggestionsPer, suggestionWindow)
	return func(w http.ResponseWriter, r *http.Request) {
		if !suggesting.allow(clientKey(r)) {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		picks, err := suggestScope(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		query := matching.Normalize(r.URL.Query().Get("q"))
		if len([]rune(query)) < minQueryRunes {
			writeJSON(w, http.StatusOK, []lobby.Suggestion{})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), lookupBudget)
		defer cancel()

		suggestions, err := deps.Hub.picker.Suggest(ctx, picks, query, maxSuggestions)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not suggest titles", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, suggestions)
	}
}

func suggestScope(query url.Values) ([]lobby.PoolPick, error) {
	poolIDs, err := idList(query.Get(poolsKey))
	if err != nil {
		return nil, fmt.Errorf("pools: %w", err)
	}
	if len(poolIDs) == 0 {
		return nil, errors.New("pools must name at least one pool")
	}
	var filters map[string]lobby.PoolFilter
	if raw := query.Get(filtersKey); raw != "" {
		if err := json.Unmarshal([]byte(raw), &filters); err != nil {
			return nil, errors.New("filters must be the settings filters object as JSON")
		}
	}
	return lobby.PicksFor(poolIDs, filters)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(payload)
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type limiter struct {
	mu      sync.Mutex
	seen    map[string]*window
	allowed int
	period  time.Duration
}

type window struct {
	count int
	until time.Time
}

func newLimiter(allowed int, period time.Duration) *limiter {
	return &limiter{seen: map[string]*window{}, allowed: allowed, period: period}
}

func (l *limiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	current, ok := l.seen[key]
	if !ok || now.After(current.until) {
		l.seen[key] = &window{count: 1, until: now.Add(l.period)}
		l.sweep(now)
		return true
	}
	if current.count >= l.allowed {
		return false
	}
	current.count++
	return true
}

func (l *limiter) sweep(now time.Time) {
	for key, held := range l.seen {
		if now.After(held.until) {
			delete(l.seen, key)
		}
	}
}
