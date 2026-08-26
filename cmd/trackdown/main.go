package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/tikugato/trackdown-backend/internal/audio"
	"github.com/tikugato/trackdown-backend/internal/auth"
	"github.com/tikugato/trackdown-backend/internal/avatars"
	"github.com/tikugato/trackdown-backend/internal/catalogue"
	"github.com/tikugato/trackdown-backend/internal/config"
	"github.com/tikugato/trackdown-backend/internal/covers"
	"github.com/tikugato/trackdown-backend/internal/daily"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/friends"
	"github.com/tikugato/trackdown-backend/internal/history"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/transport"
)

const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("startup failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	version, err := db.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	log.Info("database ready", "schema_version", version)

	sources := rankedSources(cfg)
	log.Info("catalogue sources", "kinds", catalogue.Kinds(sources))
	audioConfig := audio.Config{Dir: cfg.AudioCacheDir, MaxBytes: cfg.AudioCacheMaxBytes, TransientMaxBytes: cfg.AudioTransientMaxBytes, UserAgent: cfg.UserAgent}
	clipStore, err := audio.NewStore(audioConfig, catalogue.Upstreams(sources), db.NewAudioLedger(pool), log)
	if err != nil {
		return err
	}
	if err := clipStore.Reconcile(ctx); err != nil {
		return err
	}
	cached := clipStore.Stats()
	log.Info("audio cache ready", "songs", cached.Songs, "bytes", cached.Bytes, "cap_bytes", cfg.AudioCacheMaxBytes)

	syncers := catalogue.NewSyncers(pool, sources, log)
	if cfg.SyncEnabled {
		go syncers.Run(ctx, catalogue.Schedule{Incremental: cfg.IncrementalInterval, Reconcile: cfg.ReconcileInterval})
	} else {
		syncers.CheckCatalogue(ctx)
	}

	recorder := history.NewRecorder(pool, log)
	defer recorder.Stop()
	closedLobbies, err := history.CloseOrphanedLobbies(ctx, pool)
	if err != nil {
		return err
	}
	abandonedGames, err := history.CloseAbandonedGames(ctx, pool)
	if err != nil {
		return err
	}
	if closedLobbies > 0 || abandonedGames > 0 {
		log.Info("cleaned up after a previous run", "lobbies", closedLobbies, "games", abandonedGames)
	}
	go history.NewMaintenance(pool, cfg.MessageRetention, log).Run(ctx, cfg.MaintenanceInterval)

	scheduler := lobby.NewScheduler()
	defer scheduler.Stop()
	registry := lobby.NewRegistry(scheduler, recorder, log)
	defer registry.Shutdown()

	clips, err := transport.NewClipSigner(cfg.ClipTokenSecret, cfg.ClipTokenTTL)
	if err != nil {
		return err
	}
	origins := transport.NewOrigins(cfg.AllowedOrigins)
	if origins.Any() && cfg.Production() {
		log.Warn("ALLOWED_ORIGINS is unset, every origin can reach this API")
	}
	faces, err := avatars.NewStore(cfg.AvatarCacheDir, cfg.UserAgent)
	if err != nil {
		return err
	}
	identity, err := auth.New(authConfig(cfg), pool, registry, faces, log)
	if err != nil {
		return err
	}
	if !identity.Enabled() {
		log.Warn("Discord login is off, DISCORD_CLIENT_ID and DISCORD_CLIENT_SECRET are unset")
	} else if origins.Any() {
		log.Warn("ALLOWED_ORIGINS is unset, so the session cookie cannot be sent from a different origin")
	}
	picker := catalogue.NewPicker(pool, sources, clipStore)
	presence := transport.NewPresence()
	social := friends.New(pool, identity, presence, log)
	dailies := daily.New(pool, picker, clipStore, log)
	hub := transport.NewHub(registry, picker, clips, identity, social, presence, dailies, cfg.LeadIn, cfg.EmptyLobbyGrace, origins, log)

	server := transport.NewServer(transport.Deps{
		Addr:           cfg.ListenAddr,
		Pool:           pool,
		CatalogueReady: syncers.Ready,
		Hub:            hub,
		Auth:           identity,
		Friends:        social,
		Members:        identity,
		Daily:          dailies,
		Suggester:      transport.NewSuggester(pool),
		Clips:          clips,
		Registry:       registry,
		Audio:          clipStore,
		Covers:         covers.NewStore(cfg.UserAgent),
		Avatars:        faces,
		Metrics:        metricsFor(registry, hub, clipStore, recorder),
		Origins:        origins,
		Log:            log,
	})
	return serve(ctx, server, log)
}

func serve(ctx context.Context, server *http.Server, log *slog.Logger) error {
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Info("listening", "addr", server.Addr)

	select {
	case err := <-failed:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

func newLogger(cfg config.Config) *slog.Logger {
	options := &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)}
	if cfg.Production() {
		return slog.New(slog.NewJSONHandler(os.Stdout, options))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options))
}

func parseLevel(name string) slog.Level {
	var level slog.Level
	if err := level.UnmarshalText([]byte(name)); err != nil {
		return slog.LevelInfo
	}
	return level
}

func metricsFor(registry *lobby.Registry, hub *transport.Hub, clips *audio.Store, recorder *history.Recorder) func() transport.Metrics {
	return func() transport.Metrics {
		cached := clips.Stats()
		ingest := clips.Ingest()
		return transport.Metrics{
			Lobbies:       registry.Count(),
			Sessions:      hub.Sessions(),
			AudioSongs:    cached.Songs,
			AudioBytes:    cached.Bytes,
			IngestActive:  ingest.Active,
			IngestWaiting: ingest.Waiting,
			HistoryQueue:  recorder.Pending(),
		}
	}
}

func authConfig(cfg config.Config) auth.Config {
	return auth.Config{
		ClientID:     cfg.DiscordClientID,
		ClientSecret: cfg.DiscordClientSecret,
		RedirectURL:  cfg.DiscordRedirectURL,
		ReturnURLs:   cfg.AuthReturnURLs,
		CookieDomain: cfg.AuthCookieDomain,
		SessionLife:  cfg.AuthSessionLife,
		Secure:       cfg.Production(),
	}
}

func rankedSources(cfg config.Config) []catalogue.RankedSource {
	beatSaver := catalogue.NewBeatSaverClient(cfg.UserAgent, cfg.UpstreamMinInterval)
	sources := []catalogue.RankedSource{
		catalogue.NewScoreSaberClient(beatSaver, cfg.UserAgent, cfg.UpstreamMinInterval),
		catalogue.NewBeatLeaderClient(beatSaver, cfg.UserAgent, cfg.UpstreamMinInterval),
		catalogue.NewAccSaberClient(beatSaver, cfg.UserAgent, cfg.UpstreamMinInterval),
	}
	if cfg.OsuClientID != "" {
		sources = append(sources, catalogue.NewOsuClient(cfg.OsuClientID, cfg.OsuClientSecret, cfg.UserAgent))
	}
	return sources
}
