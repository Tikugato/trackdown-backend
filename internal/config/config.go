package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultUserAgent = "Trackdown/0.1 (+https://tikugato.dev)"

type Config struct {
	DatabaseURL            string
	ListenAddr             string
	Environment            string
	LogLevel               string
	SyncEnabled            bool
	IncrementalInterval    time.Duration
	ReconcileInterval      time.Duration
	UserAgent              string
	UpstreamMinInterval    time.Duration
	AudioCacheDir          string
	AudioCacheMaxBytes     int64
	AudioTransientMaxBytes int64
	LeadIn                 time.Duration
	ClipTokenTTL           time.Duration
	ClipTokenSecret        string
	AllowedOrigins         string
	EmptyLobbyGrace        time.Duration
	MessageRetention       time.Duration
	MaintenanceInterval    time.Duration
	DiscordClientID        string
	DiscordClientSecret    string
	DiscordRedirectURL     string
	AuthReturnURLs         []string
	AuthCookieDomain       string
	AuthSessionLife        time.Duration
	AvatarCacheDir         string
	OsuClientID            string
	OsuClientSecret        string
}

func (c Config) Production() bool {
	return c.Environment == "production"
}

func Load() (Config, error) {
	var l loader
	cfg := Config{
		DatabaseURL:            l.databaseURL(),
		ListenAddr:             l.addr("LISTEN_ADDR", ":8080"),
		Environment:            l.oneOf("ENVIRONMENT", "development", "development", "production"),
		LogLevel:               l.oneOf("LOG_LEVEL", "info", "debug", "info", "warn", "error"),
		SyncEnabled:            l.boolean("CATALOGUE_SYNC_ENABLED", true),
		IncrementalInterval:    l.duration("CATALOGUE_INCREMENTAL_INTERVAL", time.Hour),
		ReconcileInterval:      l.duration("CATALOGUE_RECONCILE_INTERVAL", 24*time.Hour),
		UserAgent:              l.text("UPSTREAM_USER_AGENT", defaultUserAgent),
		UpstreamMinInterval:    l.duration("UPSTREAM_MIN_INTERVAL", 250*time.Millisecond),
		AudioCacheDir:          l.text("AUDIO_CACHE_DIR", "data/audio"),
		AudioCacheMaxBytes:     int64(l.positive("AUDIO_CACHE_MAX_MB", 1024)) << 20,
		AudioTransientMaxBytes: int64(l.positive("AUDIO_TRANSIENT_MAX_MB", 256)) << 20,
		LeadIn:                 l.duration("ROUND_LEAD_IN", 1500*time.Millisecond),
		ClipTokenTTL:           l.duration("CLIP_TOKEN_TTL", 2*time.Minute),
		ClipTokenSecret:        env("CLIP_TOKEN_SECRET"),
		AllowedOrigins:         l.text("ALLOWED_ORIGINS", "*"),
		EmptyLobbyGrace:        l.duration("EMPTY_LOBBY_GRACE", time.Minute),
		MessageRetention:       l.duration("MESSAGE_RETENTION", 30*24*time.Hour),
		MaintenanceInterval:    l.duration("MAINTENANCE_INTERVAL", 24*time.Hour),
		DiscordClientID:        env("DISCORD_CLIENT_ID"),
		DiscordClientSecret:    env("DISCORD_CLIENT_SECRET"),
		DiscordRedirectURL:     l.absoluteURL("DISCORD_REDIRECT_URL"),
		AuthReturnURLs:         l.absoluteURLList("AUTH_RETURN_URL"),
		AuthCookieDomain:       env("AUTH_COOKIE_DOMAIN"),
		AuthSessionLife:        l.duration("AUTH_SESSION_LIFE", 30*24*time.Hour),
		AvatarCacheDir:         l.text("AVATAR_CACHE_DIR", "data/avatars"),
		OsuClientID:            env("OSU_CLIENT_ID"),
		OsuClientSecret:        env("OSU_CLIENT_SECRET"),
	}
	l.discordComplete(cfg)
	l.osuComplete(cfg)
	if len(l.problems) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.Join(l.problems, "; "))
	}
	return cfg, nil
}

type loader struct {
	problems []string
}

func env(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func parseReason(err error) string {
	var parsed *url.Error
	if errors.As(err, &parsed) {
		return parsed.Err.Error()
	}
	return "could not be parsed"
}

func (l *loader) reject(format string, args ...any) {
	l.problems = append(l.problems, fmt.Sprintf(format, args...))
}

func (l *loader) text(name, fallback string) string {
	if value := env(name); value != "" {
		return value
	}
	return fallback
}

func (l *loader) databaseURL() string {
	value := env("DATABASE_URL")
	switch {
	case value == "":
		l.reject("DATABASE_URL is required")
	default:
		if _, err := url.Parse(value); err != nil {
			l.reject("DATABASE_URL is not a valid URL, %s", parseReason(err))
		}
	}
	return value
}

func (l *loader) oneOf(name, fallback string, allowed ...string) string {
	value := l.text(name, fallback)
	for _, candidate := range allowed {
		if value == candidate {
			return value
		}
	}
	l.reject("%s must be %s", name, strings.Join(allowed, ", "))
	return fallback
}

func (l *loader) boolean(name string, fallback bool) bool {
	raw := env(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		l.reject("%s must be true or false, got %q", name, raw)
		return fallback
	}
	return value
}

func (l *loader) duration(name string, fallback time.Duration) time.Duration {
	raw := env(name)
	if raw == "" {
		return fallback
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		l.reject("%s must be a positive duration such as 1h, got %q", name, raw)
		return fallback
	}
	return value
}

func (l *loader) addr(name, fallback string) string {
	value := l.text(name, fallback)
	host, port, found := strings.Cut(value, ":")
	if !found {
		l.reject("%s must include a port, got %q", name, value)
		return fallback
	}
	if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
		l.reject("%s port must be between 1 and 65535, got %q", name, port)
	}
	if strings.Contains(host, "/") {
		l.reject("%s must be host:port, got %q", name, value)
	}
	return value
}

func (l *loader) positive(name string, fallback int) int {
	raw := env(name)
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		l.reject("%s must be a positive whole number, got %q", name, raw)
		return fallback
	}
	return value
}

func (l *loader) absoluteURL(name string) string {
	value := env(name)
	if value == "" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		l.reject("%s must be an absolute URL such as https://trackdown.tikugato.dev, got %q", name, value)
	}
	return value
}

func (l *loader) absoluteURLList(name string) []string {
	var list []string
	for _, entry := range strings.Split(env(name), ",") {
		value := strings.TrimSpace(entry)
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			l.reject("%s entries must be absolute URLs such as https://trackdown.tikugato.dev, got %q", name, value)
			continue
		}
		list = append(list, value)
	}
	return list
}

func (l *loader) osuComplete(cfg Config) {
	switch {
	case cfg.OsuClientID != "" && cfg.OsuClientSecret == "":
		l.reject("osu! sync also needs OSU_CLIENT_SECRET")
	case cfg.OsuClientID == "" && cfg.OsuClientSecret != "":
		l.reject("osu! sync also needs OSU_CLIENT_ID")
	}
}

func (l *loader) discordComplete(cfg Config) {
	if cfg.DiscordClientID == "" && cfg.DiscordClientSecret == "" {
		return
	}
	var returns string
	if len(cfg.AuthReturnURLs) > 0 {
		returns = cfg.AuthReturnURLs[0]
	}
	needed := [][2]string{
		{"DISCORD_CLIENT_ID", cfg.DiscordClientID},
		{"DISCORD_CLIENT_SECRET", cfg.DiscordClientSecret},
		{"DISCORD_REDIRECT_URL", cfg.DiscordRedirectURL},
		{"AUTH_RETURN_URL", returns},
	}
	var missing []string
	for _, pair := range needed {
		if pair[1] == "" {
			missing = append(missing, pair[0])
		}
	}
	if len(missing) > 0 {
		l.reject("Discord login also needs %s", strings.Join(missing, ", "))
	}
}
