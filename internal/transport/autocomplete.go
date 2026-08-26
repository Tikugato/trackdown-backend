package transport

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

const (
	minQueryRunes    = 3
	maxSuggestions   = 15
	lookupBudget     = 2 * time.Second
	suggestionsPer   = 20
	suggestionWindow = time.Second
)

type Suggester struct {
	pool    *pgxpool.Pool
	limiter *limiter
}

func NewSuggester(pool *pgxpool.Pool) *Suggester {
	return &Suggester{pool: pool, limiter: newLimiter(suggestionsPer, suggestionWindow)}
}

func (s *Suggester) Handle(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow(clientKey(r)) {
		http.Error(w, "slow down", http.StatusTooManyRequests)
		return
	}
	query := matching.Normalize(r.URL.Query().Get("q"))
	if len([]rune(query)) < minQueryRunes {
		writeJSON(w, http.StatusOK, []string{})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), lookupBudget)
	defer cancel()

	suggestions, err := db.SuggestTitles(ctx, s.pool, query, maxSuggestions)
	if err != nil {
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, suggestions)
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
