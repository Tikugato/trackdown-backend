package transport

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/avatars"
	"github.com/tikugato/trackdown-backend/internal/covers"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	healthTimeout     = 2 * time.Second
	queryTimeout      = 2 * time.Second
	countsPerSecond   = 10
	maxCountBody      = 16 << 10
	clipTimeout       = 15 * time.Second
	readHeaderTimeout = 5 * time.Second
	defaultPageSize   = 50
	maxPageSize       = 200
)

type AvatarReader interface {
	Read(key string) ([]byte, error)
}

type CoverBlurrer interface {
	Blurred(ctx context.Context, sourceURL string) ([]byte, error)
}

type ClipCutter interface {
	Clip(ctx context.Context, source, hash string, offset, length time.Duration) ([]byte, error)
}

type Mountable interface {
	Routes(mux *http.ServeMux)
}

type Deps struct {
	Addr           string
	Pool           *pgxpool.Pool
	CatalogueReady func() bool
	Hub            *Hub
	Auth           Mountable
	Friends        Mountable
	Members        Members
	Daily          DailyPlayer
	Clips          *ClipSigner
	Registry       *lobby.Registry
	Audio          ClipCutter
	Covers         CoverBlurrer
	Avatars        AvatarReader
	Metrics        func() Metrics
	Origins        Origins
	Log            *slog.Logger
}

type Metrics struct {
	Lobbies       int   `json:"lobbies"`
	Sessions      int64 `json:"sessions"`
	AudioSongs    int   `json:"audio_songs"`
	AudioBytes    int64 `json:"audio_bytes"`
	IngestActive  int   `json:"ingest_active"`
	IngestWaiting int   `json:"ingest_waiting"`
	HistoryQueue  int   `json:"history_queue"`
}

func NewServer(deps Deps) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler(deps))
	mux.HandleFunc("GET /ws", deps.Hub.Serve)
	mux.HandleFunc("GET /clip/{token}", clipHandler(deps))
	mux.HandleFunc("GET /cover/{token}", coverHandler(deps))
	if deps.Avatars != nil {
		mux.HandleFunc("GET /avatar/{key}", avatarHandler(deps))
	}
	mux.HandleFunc("GET /autocomplete", suggestHandler(deps))
	mux.HandleFunc("GET /pools", poolsHandler(deps))
	mux.HandleFunc("POST /pools/count", poolCountHandler(deps))
	mux.HandleFunc("GET /pools/{id}/leaderboard", leaderboardHandler(deps))
	mux.HandleFunc("GET /leaderboards", boardHandler(deps))
	mux.HandleFunc("GET /daily/standings", dailyBoardHandler(deps))
	mux.HandleFunc("GET /daily/distribution", dailyDistributionHandler(deps))
	mux.HandleFunc("GET /daily/history", dailyHistoryHandler(deps))
	mux.HandleFunc("GET /players/{id}", profileHandler(deps))
	if deps.Metrics != nil {
		mux.HandleFunc("GET /metrics", metricsHandler(deps))
	}
	if deps.Auth != nil {
		deps.Auth.Routes(mux)
	}
	if deps.Friends != nil {
		deps.Friends.Routes(mux)
	}
	return &http.Server{
		Addr:              deps.Addr,
		Handler:           deps.Origins.Wrap(mux),
		ReadHeaderTimeout: readHeaderTimeout,
	}
}

type poolCountRequest struct {
	PoolIDs []string                    `json:"pools"`
	Filters map[string]lobby.PoolFilter `json:"filters"`
}

func poolCountHandler(deps Deps) http.HandlerFunc {
	counting := newLimiter(countsPerSecond, time.Second)
	return func(w http.ResponseWriter, r *http.Request) {
		if !counting.allow(clientKey(r)) {
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		var wanted poolCountRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCountBody)).Decode(&wanted); err != nil {
			http.Error(w, "body must be pools and filters as JSON", http.StatusBadRequest)
			return
		}
		picks, err := lobby.PicksFor(wanted.PoolIDs, wanted.Filters)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
		defer cancel()
		counts, err := deps.Hub.picker.Count(ctx, picks)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not count pool songs", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, counts)
	}
}

func poolsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
		defer cancel()

		pools, err := db.ListPools(ctx, deps.Pool)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not list pools", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, pools)
	}
}

func leaderboardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
		defer cancel()

		limit, offset := page(r)
		board, err := db.Leaderboard(ctx, deps.Pool, r.PathValue("id"), limit, offset)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read leaderboard", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, board)
	}
}

func page(r *http.Request) (int, int) {
	limit := min(whole(r.URL.Query().Get("limit"), defaultPageSize), maxPageSize)
	return limit, whole(r.URL.Query().Get("offset"), 0)
}

func whole(raw string, fallback int) int {
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return fallback
	}
	return value
}

func metricsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, deps.Metrics())
	}
}

func healthHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
		defer cancel()

		if err := deps.Pool.Ping(ctx); err != nil {
			deps.Log.ErrorContext(ctx, "health check failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unhealthy", "database": "unreachable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":    "ok",
			"database":  "ok",
			"catalogue": catalogueState(deps.CatalogueReady),
		})
	}
}

func clipHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), clipTimeout)
		defer cancel()

		clip, err := resolveClip(ctx, deps, r.PathValue("token"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/ogg")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(clip)
	}
}

func coverHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), clipTimeout)
		defer cancel()

		media, err := mediaFor(ctx, deps, r.PathValue("token"))
		if err != nil || !media.CoverRevealed || media.CoverURL == "" {
			http.NotFound(w, r)
			return
		}
		blurred, err := deps.Covers.Blurred(ctx, media.CoverURL)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not blur cover", "error", err)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", covers.ContentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Write(blurred)
	}
}

func resolveClip(ctx context.Context, deps Deps, token string) ([]byte, error) {
	found, err := mediaFor(ctx, deps, token)
	if err != nil {
		return nil, err
	}
	return deps.Audio.Clip(ctx, found.Source, found.AudioHash, found.Offset, found.Length)
}

func mediaFor(ctx context.Context, deps Deps, token string) (lobby.RoundMedia, error) {
	claim, err := deps.Clips.Verify(token)
	if err != nil {
		return lobby.RoundMedia{}, err
	}
	if claim.Realm == RealmDaily {
		if deps.Daily == nil {
			return lobby.RoundMedia{}, errNoDaily
		}
		return deps.Daily.MediaFor(ctx, claim.ScopeID, claim.ItemID, claim.PlayerID)
	}
	target, ok := deps.Registry.ByID(claim.ScopeID)
	if !ok {
		return lobby.RoundMedia{}, lobby.ErrLobbyGone
	}
	return target.MediaFor(ctx, claim.ItemID, claim.PlayerID)
}

func catalogueState(ready func() bool) string {
	if ready() {
		return "ready"
	}
	return "building"
}

func avatarHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := deps.Avatars.Read(r.PathValue("key"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", avatars.ContentType)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Write(body)
	}
}
