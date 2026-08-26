package audio

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const (
	clipHoldTime = 2 * time.Minute
	transientDir = "transient"
)

type Config struct {
	Dir               string
	MaxBytes          int64
	TransientMaxBytes int64
	UserAgent         string
}

type Store struct {
	retained  *cache
	transient *cache
	upstreams map[string]Resolver
	ingester  *ingester
	clips     *media.Cache
}

func NewStore(cfg Config, upstreams map[string]Resolver, ledger Ledger, log *slog.Logger) (*Store, error) {
	retained, err := newCache(cfg.Dir, cfg.MaxBytes, ledger, log.With("cache", "retained"))
	if err != nil {
		return nil, err
	}
	transient, err := newCache(filepath.Join(cfg.Dir, transientDir), cfg.TransientMaxBytes, noLedger{}, log.With("cache", "transient"))
	if err != nil {
		return nil, err
	}
	return &Store{
		retained:  retained,
		transient: transient,
		upstreams: upstreams,
		ingester:  newIngester(upstreams, cfg.UserAgent),
		clips:     media.NewCache(clipHoldTime),
	}, nil
}

func (s *Store) Stats() Stats {
	return s.retained.stats()
}

func (s *Store) Reconcile(ctx context.Context) error {
	return s.retained.reconcile(ctx)
}

func (s *Store) Clip(ctx context.Context, source, hash string, offset, length time.Duration) ([]byte, error) {
	hash = strings.ToLower(hash)
	key := clipKey(hash, offset, length)
	if held, ok := s.clips.Get(key); ok {
		return held, nil
	}
	path, err := s.ensure(ctx, source, hash)
	if err != nil {
		return nil, err
	}
	clip, err := cut(ctx, path, offset, length)
	if err != nil {
		return nil, err
	}
	s.clips.Put(key, clip)
	return clip, nil
}

func (s *Store) Warm(ctx context.Context, source, hash string) error {
	_, err := s.ensure(ctx, source, strings.ToLower(hash))
	return err
}

func (s *Store) ensure(ctx context.Context, source, hash string) (string, error) {
	held := s.cacheFor(source)
	path := held.pathFor(hash)
	if held.touch(hash) {
		return path, nil
	}
	if err := s.ingester.once(ctx, source, hash, path); err != nil {
		return "", fmt.Errorf("ingest %s: %w", hash, err)
	}
	if err := held.admit(ctx, hash, path); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) cacheFor(source string) *cache {
	if upstream, ok := s.upstreams[source]; ok && !upstream.Retained() {
		return s.transient
	}
	return s.retained
}

func clipKey(hash string, offset, length time.Duration) string {
	return hash + ":" + strconv.FormatInt(offset.Milliseconds(), 10) + ":" + strconv.FormatInt(length.Milliseconds(), 10)
}

type IngestStats struct {
	Active  int
	Waiting int
}

func (s *Store) Ingest() IngestStats {
	return s.ingester.stats()
}
