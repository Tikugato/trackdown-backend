package audio

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRecorder struct {
	mu     sync.Mutex
	cached map[string]bool
}

func newRecorder() *fakeRecorder {
	return &fakeRecorder{cached: map[string]bool{}}
}

func (r *fakeRecorder) SetAudioCached(_ context.Context, hash string, cached bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cached[hash] = cached
	return nil
}

func (r *fakeRecorder) ReconcileAudioCached(_ context.Context, hashes []string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, hash := range hashes {
		r.cached[hash] = true
	}
	return int64(len(hashes)), nil
}

func (r *fakeRecorder) state(hash string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cached[hash]
}

type fakeResolver struct{ calls atomic.Int64 }

func (f *fakeResolver) DownloadURL(_ context.Context, hash string) (string, error) {
	f.calls.Add(1)
	return "https://example.invalid/" + hash, nil
}

func (f *fakeResolver) Retained() bool { return true }

type transientResolver struct{}

func (transientResolver) DownloadURL(_ context.Context, hash string) (string, error) {
	return "https://example.invalid/" + hash, nil
}

func (transientResolver) Retained() bool { return false }

const testSource = "test"

func testConfig(dir string, maxBytes int64) Config {
	return Config{Dir: dir, MaxBytes: maxBytes, TransientMaxBytes: 200, UserAgent: "test"}
}

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func storeWithFakeIngest(t *testing.T, maxBytes int64, size int, delay time.Duration) (*Store, *fakeRecorder, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	recorder := newRecorder()
	upstreams := map[string]Resolver{testSource: &fakeResolver{}, "transient": transientResolver{}}
	store, err := NewStore(testConfig(t.TempDir(), maxBytes), upstreams, recorder, quietLog())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	var fetches, peak, running atomic.Int64
	store.ingester.fetch = func(_ context.Context, _, _, destination string) error {
		fetches.Add(1)
		active := running.Add(1)
		for {
			highest := peak.Load()
			if active <= highest || peak.CompareAndSwap(highest, active) {
				break
			}
		}
		time.Sleep(delay)
		running.Add(-1)
		return os.WriteFile(destination, make([]byte, size), 0o644)
	}
	return store, recorder, &fetches, &peak
}

func TestEvictsLeastRecentlyUsedOverTheCap(t *testing.T) {
	store, recorder, _, _ := storeWithFakeIngest(t, 300, 100, 0)
	ctx := context.Background()

	for _, hash := range []string{"aaaa", "bbbb", "cccc"} {
		if _, err := store.ensure(ctx, testSource, hash); err != nil {
			t.Fatalf("ensure %s: %v", hash, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := store.Stats(); got.Songs != 3 || got.Bytes != 300 {
		t.Fatalf("stats = %+v, want 3 songs and 300 bytes", got)
	}

	if _, err := store.ensure(ctx, testSource, "aaaa"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := store.ensure(ctx, testSource, "dddd"); err != nil {
		t.Fatal(err)
	}

	stats := store.Stats()
	if stats.Songs != 3 || stats.Bytes != 300 {
		t.Errorf("stats = %+v, want the cap held at 3 songs and 300 bytes", stats)
	}
	if _, evicted := store.retained.entries["bbbb"]; evicted {
		t.Error("bbbb was the least recently used and should have been evicted")
	}
	if _, kept := store.retained.entries["aaaa"]; !kept {
		t.Error("aaaa was touched most recently and should have survived")
	}
	if recorder.state("bbbb") {
		t.Error("audio_cached must be cleared for an evicted song")
	}
	if _, err := os.Stat(store.retained.pathFor("bbbb")); !os.IsNotExist(err) {
		t.Error("the evicted file is still on disk")
	}
}

func TestConcurrentRequestsForOneSongIngestOnce(t *testing.T) {
	store, _, fetches, _ := storeWithFakeIngest(t, 1<<20, 100, 50*time.Millisecond)
	ctx := context.Background()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.ensure(ctx, testSource, "aaaa"); err != nil {
				t.Errorf("ensure: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := fetches.Load(); got != 1 {
		t.Errorf("ran %d ingests for one song, want 1", got)
	}
}

func TestIngestNeverExceedsTwoAtOnce(t *testing.T) {
	store, _, fetches, peak := storeWithFakeIngest(t, 1<<20, 100, 40*time.Millisecond)
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.ensure(ctx, testSource, fmt.Sprintf("hash%d", i)); err != nil {
				t.Errorf("ensure: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := fetches.Load(); got != 8 {
		t.Errorf("ran %d ingests for 8 songs, want 8", got)
	}
	if got := peak.Load(); got > ingestConcurrency {
		t.Errorf("peak concurrent ingests = %d, want at most %d", got, ingestConcurrency)
	}
}

func TestScanRebuildsTheIndexAndClearsPartials(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "aaaa.opus"), make([]byte, 120), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bbbb.opus.partial"), make([]byte, 999), 0o644); err != nil {
		t.Fatal(err)
	}
	recorder := newRecorder()
	store, err := NewStore(testConfig(dir, 1<<20), map[string]Resolver{testSource: &fakeResolver{}}, recorder, quietLog())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if got := store.Stats(); got.Songs != 1 || got.Bytes != 120 {
		t.Errorf("stats = %+v, want 1 song and 120 bytes", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "bbbb.opus.partial")); !os.IsNotExist(err) {
		t.Error("an interrupted ingest left a .partial file behind")
	}
	if err := store.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if !recorder.state("aaaa") {
		t.Error("audio_cached was not reconciled from what is actually on disk")
	}
}

func TestAudioFromATransientUpstreamNeverJoinsTheRetainedCache(t *testing.T) {
	store, recorder, _, _ := storeWithFakeIngest(t, 1<<20, 100, 0)
	ctx := context.Background()

	for _, hash := range []string{"aaaa", "bbbb", "cccc"} {
		if _, err := store.ensure(ctx, "transient", hash); err != nil {
			t.Fatalf("ensure %s: %v", hash, err)
		}
		time.Sleep(2 * time.Millisecond)
	}

	if got := store.Stats(); got.Songs != 0 || got.Bytes != 0 {
		t.Errorf("retained stats = %+v, want nothing from a source whose audio only passes through", got)
	}
	if got := store.transient.stats(); got.Songs != 2 || got.Bytes != 200 {
		t.Errorf("transient stats = %+v, want the small cap holding 2 songs and 200 bytes", got)
	}
	if _, kept := store.transient.entries["aaaa"]; kept {
		t.Error("aaaa was the oldest transient clip and should have been dropped")
	}
	if recorder.state("bbbb") || recorder.state("cccc") {
		t.Error("audio_cached must never be set for audio that is not retained")
	}
	if _, err := os.Stat(store.retained.pathFor("bbbb")); !os.IsNotExist(err) {
		t.Error("a transient clip landed in the retained directory")
	}
}
