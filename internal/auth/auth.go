package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"

	"github.com/tikugato/trackdown-backend/internal/avatars"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	sessionCookie   = "trackdown_session"
	stateCookie     = "trackdown_state"
	cookiePath      = "/"
	stateLife       = 10 * time.Minute
	lookupTimeout   = 2 * time.Second
	upstreamTimeout = 10 * time.Second
	tokenBytes      = 32
)

var (
	ErrNoSession = errors.New("no signed in player on this request")
	ErrBadState  = errors.New("login state did not match")
)

type Config struct {
	ClientID     string
	ClientSecret string
	RedirectURLs []string
	ReturnURLs   []string
	CookieDomain string
	SessionLife  time.Duration
	Secure       bool
}

func (c Config) Enabled() bool {
	return c.ClientID != "" && c.ClientSecret != ""
}

type Mirrorer interface {
	Ingest(ctx context.Context, discordUserID, avatarHash string) (avatars.Mirrored, error)
}

type Seating interface {
	SeatedAnywhere(ctx context.Context, playerID string) bool
}

type site struct {
	landing  *url.URL
	callback string
}

type Auth struct {
	cfg     Config
	oauth   *oauth2.Config
	people  *store
	seats   Seating
	avatars Mirrorer
	sites   []site
	userURL string
	log     *slog.Logger
}

func New(cfg Config, pool db.Queryer, seats Seating, mirrorer Mirrorer, log *slog.Logger) (*Auth, error) {
	sites, err := parseSites(cfg.ReturnURLs, cfg.RedirectURLs)
	if err != nil {
		return nil, err
	}
	if cfg.Enabled() && len(sites) == 0 {
		return nil, fmt.Errorf("discord login needs at least one return url")
	}
	return &Auth{
		cfg:     cfg,
		oauth:   discordOAuth(cfg),
		people:  &store{pool: pool},
		seats:   seats,
		avatars: mirrorer,
		sites:   sites,
		userURL: discordUserURL,
		log:     log,
	}, nil
}

func (a *Auth) Principal(r *http.Request) (lobby.Player, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return lobby.Player{}, ErrNoSession
	}
	ctx, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	defer cancel()
	return a.people.bySession(ctx, hashToken(cookie.Value))
}

func (a *Auth) cookie(name, value string, life time.Duration) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     cookiePath,
		Domain:   a.cfg.CookieDomain,
		MaxAge:   int(life.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.Secure,
		SameSite: a.sameSite(),
	}
}

func (a *Auth) sameSite() http.SameSite {
	if a.cfg.Secure {
		return http.SameSiteNoneMode
	}
	return http.SameSiteLaxMode
}

func parseSites(returns, redirects []string) ([]site, error) {
	if len(returns) != len(redirects) {
		return nil, fmt.Errorf("every return url needs its own discord callback, got %d and %d", len(returns), len(redirects))
	}
	sites := make([]site, 0, len(returns))
	for index, entry := range returns {
		parsed, err := url.Parse(entry)
		if err != nil {
			return nil, fmt.Errorf("parse auth return url %q: %w", entry, err)
		}
		sites = append(sites, site{landing: parsed, callback: redirects[index]})
	}
	return sites, nil
}

func (a *Auth) clear(name string) *http.Cookie {
	dead := a.cookie(name, "", 0)
	dead.MaxAge = -1
	return dead
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("mint token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (a *Auth) Enabled() bool {
	return a.cfg.Enabled()
}
