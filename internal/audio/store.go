package audio

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const (
	cacheExtension = ".opus"
	clipHoldTime   = 2 * time.Minute
)

type Ledger interface {
	SetAudioCached(ctx context.Context, hash string, cached bool) error
	ReconcileAudioCached(ctx context.Context, cachedHashes []string) (int64, error)
}

type entry struct {
	size     int64
	lastUsed time.Time
}

type Store struct {
	dir      string
	maxBytes int64
	ledger   Ledger
	log      *slog.Logger
	ingester *ingester

	mu      sync.Mutex
	entries map[string]*entry
	total   int64

	clips *media.Cache
}

type Stats struct {
	Songs int
	Bytes int64
}

func NewStore(dir string, maxBytes int64, resolver Resolver, ledger Ledger, userAgent string, log *slog.Logger) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create audio cache directory: %w", err)
	}
	store := &Store{
		dir:      dir,
		maxBytes: maxBytes,
		ledger:   ledger,
		log:      log,
		ingester: newIngester(resolver, userAgent),
		entries:  make(map[string]*entry),
		clips:    media.NewCache(clipHoldTime),
	}
	if err := store.scan(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) scan() error {
	found, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("read audio cache directory: %w", err)
	}
	for _, file := range found {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, cacheExtension) {
			s.removeStray(name, file.IsDir())
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		s.entries[strings.TrimSuffix(name, cacheExtension)] = &entry{size: info.Size(), lastUsed: info.ModTime()}
		s.total += info.Size()
	}
	return nil
}

func (s *Store) removeStray(name string, isDir bool) {
	if isDir || !strings.HasSuffix(name, ".partial") {
		return
	}
	os.Remove(filepath.Join(s.dir, name))
}

func (s *Store) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{Songs: len(s.entries), Bytes: s.total}
}

func (s *Store) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	hashes := make([]string, 0, len(s.entries))
	for hash := range s.entries {
		hashes = append(hashes, hash)
	}
	s.mu.Unlock()

	corrected, err := s.ledger.ReconcileAudioCached(ctx, hashes)
	if err != nil {
		return err
	}
	if corrected > 0 {
		s.log.InfoContext(ctx, "audio cache flags corrected", "rows", corrected)
	}
	return nil
}

func (s *Store) Clip(ctx context.Context, hash string, offset, length time.Duration) ([]byte, error) {
	hash = strings.ToLower(hash)
	key := clipKey(hash, offset, length)
	if held, ok := s.clips.Get(key); ok {
		return held, nil
	}
	path, err := s.ensure(ctx, hash)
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

func (s *Store) Warm(ctx context.Context, hash string) error {
	_, err := s.ensure(ctx, strings.ToLower(hash))
	return err
}

func (s *Store) ensure(ctx context.Context, hash string) (string, error) {
	path := s.pathFor(hash)
	if s.touch(hash) {
		return path, nil
	}
	if err := s.ingester.once(ctx, hash, path); err != nil {
		return "", fmt.Errorf("ingest %s: %w", hash, err)
	}
	if err := s.admit(ctx, hash, path); err != nil {
		return "", err
	}
	return path, nil
}

func (s *Store) touch(hash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, ok := s.entries[hash]
	if !ok {
		return false
	}
	if _, err := os.Stat(s.pathFor(hash)); err != nil {
		s.total -= found.size
		delete(s.entries, hash)
		return false
	}
	found.lastUsed = time.Now()
	return true
}

func (s *Store) admit(ctx context.Context, hash, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat cached audio: %w", err)
	}
	s.mu.Lock()
	if previous, ok := s.entries[hash]; ok {
		s.total -= previous.size
	}
	s.entries[hash] = &entry{size: info.Size(), lastUsed: time.Now()}
	s.total += info.Size()
	evicted := s.overflow()
	s.mu.Unlock()

	if err := s.ledger.SetAudioCached(ctx, hash, true); err != nil {
		return err
	}
	s.discard(ctx, evicted)
	return nil
}

func (s *Store) overflow() []string {
	var evicted []string
	for s.total > s.maxBytes {
		hash, found := s.oldest()
		if !found {
			return evicted
		}
		s.total -= s.entries[hash].size
		delete(s.entries, hash)
		evicted = append(evicted, hash)
	}
	return evicted
}

func (s *Store) oldest() (string, bool) {
	var chosen string
	var oldest time.Time
	for hash, held := range s.entries {
		if chosen == "" || held.lastUsed.Before(oldest) {
			chosen, oldest = hash, held.lastUsed
		}
	}
	return chosen, chosen != ""
}

func (s *Store) discard(ctx context.Context, hashes []string) {
	for _, hash := range hashes {
		if err := os.Remove(s.pathFor(hash)); err != nil {
			s.log.WarnContext(ctx, "could not delete evicted audio", "error", err)
		}
		if err := s.ledger.SetAudioCached(ctx, hash, false); err != nil {
			s.log.WarnContext(ctx, "could not clear audio_cached", "error", err)
		}
	}
	if len(hashes) > 0 {
		s.log.InfoContext(ctx, "audio cache evicted", "songs", len(hashes))
	}
}

func clipKey(hash string, offset, length time.Duration) string {
	return hash + ":" + strconv.FormatInt(offset.Milliseconds(), 10) + ":" + strconv.FormatInt(length.Milliseconds(), 10)
}

func (s *Store) pathFor(hash string) string {
	return filepath.Join(s.dir, hash+cacheExtension)
}

type IngestStats struct {
	Active  int
	Waiting int
}

func (s *Store) Ingest() IngestStats {
	return s.ingester.stats()
}
