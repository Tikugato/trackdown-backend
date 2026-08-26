package audio

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const cacheExtension = ".opus"

type Ledger interface {
	SetAudioCached(ctx context.Context, hash string, cached bool) error
	ReconcileAudioCached(ctx context.Context, cachedHashes []string) (int64, error)
}

type noLedger struct{}

func (noLedger) SetAudioCached(context.Context, string, bool) error { return nil }

func (noLedger) ReconcileAudioCached(context.Context, []string) (int64, error) { return 0, nil }

type entry struct {
	size     int64
	lastUsed time.Time
}

type cache struct {
	dir      string
	maxBytes int64
	ledger   Ledger
	log      *slog.Logger

	mu      sync.Mutex
	entries map[string]*entry
	total   int64
}

type Stats struct {
	Songs int
	Bytes int64
}

func newCache(dir string, maxBytes int64, ledger Ledger, log *slog.Logger) (*cache, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create audio cache directory: %w", err)
	}
	held := &cache{dir: dir, maxBytes: maxBytes, ledger: ledger, log: log, entries: make(map[string]*entry)}
	if err := held.scan(); err != nil {
		return nil, err
	}
	return held, nil
}

func (c *cache) scan() error {
	found, err := os.ReadDir(c.dir)
	if err != nil {
		return fmt.Errorf("read audio cache directory: %w", err)
	}
	for _, file := range found {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, cacheExtension) {
			c.removeStray(name, file.IsDir())
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		c.entries[strings.TrimSuffix(name, cacheExtension)] = &entry{size: info.Size(), lastUsed: info.ModTime()}
		c.total += info.Size()
	}
	return nil
}

func (c *cache) removeStray(name string, isDir bool) {
	if isDir || !strings.HasSuffix(name, ".partial") {
		return
	}
	os.Remove(filepath.Join(c.dir, name))
}

func (c *cache) stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{Songs: len(c.entries), Bytes: c.total}
}

func (c *cache) hashes() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	hashes := make([]string, 0, len(c.entries))
	for hash := range c.entries {
		hashes = append(hashes, hash)
	}
	return hashes
}

func (c *cache) reconcile(ctx context.Context) error {
	corrected, err := c.ledger.ReconcileAudioCached(ctx, c.hashes())
	if err != nil {
		return err
	}
	if corrected > 0 {
		c.log.InfoContext(ctx, "audio cache flags corrected", "rows", corrected)
	}
	return nil
}

func (c *cache) touch(hash string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	found, ok := c.entries[hash]
	if !ok {
		return false
	}
	if _, err := os.Stat(c.pathFor(hash)); err != nil {
		c.total -= found.size
		delete(c.entries, hash)
		return false
	}
	found.lastUsed = time.Now()
	return true
}

func (c *cache) admit(ctx context.Context, hash, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat cached audio: %w", err)
	}
	c.mu.Lock()
	if previous, ok := c.entries[hash]; ok {
		c.total -= previous.size
	}
	c.entries[hash] = &entry{size: info.Size(), lastUsed: time.Now()}
	c.total += info.Size()
	evicted := c.overflow()
	c.mu.Unlock()

	if err := c.ledger.SetAudioCached(ctx, hash, true); err != nil {
		return err
	}
	c.discard(ctx, evicted)
	return nil
}

func (c *cache) overflow() []string {
	var evicted []string
	for c.total > c.maxBytes {
		hash, found := c.oldest()
		if !found {
			return evicted
		}
		c.total -= c.entries[hash].size
		delete(c.entries, hash)
		evicted = append(evicted, hash)
	}
	return evicted
}

func (c *cache) oldest() (string, bool) {
	var chosen string
	var oldest time.Time
	for hash, held := range c.entries {
		if chosen == "" || held.lastUsed.Before(oldest) {
			chosen, oldest = hash, held.lastUsed
		}
	}
	return chosen, chosen != ""
}

func (c *cache) discard(ctx context.Context, hashes []string) {
	for _, hash := range hashes {
		if err := os.Remove(c.pathFor(hash)); err != nil {
			c.log.WarnContext(ctx, "could not delete evicted audio", "error", err)
		}
		if err := c.ledger.SetAudioCached(ctx, hash, false); err != nil {
			c.log.WarnContext(ctx, "could not clear audio_cached", "error", err)
		}
	}
	if len(hashes) > 0 {
		c.log.InfoContext(ctx, "audio cache evicted", "songs", len(hashes))
	}
}

func (c *cache) pathFor(hash string) string {
	return filepath.Join(c.dir, hash+cacheExtension)
}
