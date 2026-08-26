package audio

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	ingestConcurrency = 2
	maxZipBytes       = 128 << 20
	downloadTimeout   = 2 * time.Minute
)

type Resolver interface {
	DownloadURL(ctx context.Context, hash string) (string, error)
	Retained() bool
}

type ingester struct {
	resolvers map[string]Resolver
	userAgent string
	client    *http.Client
	semaphore chan struct{}
	fetch     func(ctx context.Context, source, hash, destination string) error

	mu       sync.Mutex
	inFlight map[string]*call
}

type call struct {
	done chan struct{}
	err  error
}

func newIngester(resolvers map[string]Resolver, userAgent string) *ingester {
	made := &ingester{
		resolvers: resolvers,
		userAgent: userAgent,
		client:    &http.Client{Timeout: downloadTimeout},
		semaphore: make(chan struct{}, ingestConcurrency),
		inFlight:  make(map[string]*call),
	}
	made.fetch = made.downloadAndTranscode
	return made
}

func (i *ingester) once(ctx context.Context, source, hash, destination string) error {
	i.mu.Lock()
	if existing, running := i.inFlight[hash]; running {
		i.mu.Unlock()
		select {
		case <-existing.done:
			return existing.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	pending := &call{done: make(chan struct{})}
	i.inFlight[hash] = pending
	i.mu.Unlock()

	pending.err = i.bounded(ctx, source, hash, destination)
	close(pending.done)

	i.mu.Lock()
	delete(i.inFlight, hash)
	i.mu.Unlock()
	return pending.err
}

func (i *ingester) bounded(ctx context.Context, source, hash, destination string) error {
	select {
	case i.semaphore <- struct{}{}:
		defer func() { <-i.semaphore }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return i.fetch(ctx, source, hash, destination)
}

func (i *ingester) downloadAndTranscode(ctx context.Context, source, hash, destination string) error {
	resolver, ok := i.resolvers[source]
	if !ok {
		return fmt.Errorf("no audio upstream for source %q", source)
	}
	url, err := resolver.DownloadURL(ctx, hash)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "trackdown-ingest-")
	if err != nil {
		return fmt.Errorf("ingest work directory: %w", err)
	}
	defer os.RemoveAll(work)

	archivePath := filepath.Join(work, "map.zip")
	if err := i.download(ctx, url, archivePath); err != nil {
		return err
	}
	extracted, err := extractAudio(archivePath, work)
	if err != nil {
		return err
	}
	staged := destination + ".partial"
	if err := transcode(ctx, extracted, staged); err != nil {
		os.Remove(staged)
		return err
	}
	return os.Rename(staged, destination)
}

func (i *ingester) download(ctx context.Context, url, destination string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build download request: %w", err)
	}
	request.Header.Set("User-Agent", i.userAgent)

	response, err := i.client.Do(request)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s returned %s", url, response.Status)
	}
	return writeFile(destination, io.LimitReader(response.Body, maxZipBytes))
}

func extractAudio(archivePath, work string) (string, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", fmt.Errorf("open map zip: %w", err)
	}
	defer reader.Close()

	chosen := largestAudio(reader.File)
	if chosen == nil {
		return "", fmt.Errorf("no audio track inside the map zip")
	}
	opened, err := chosen.Open()
	if err != nil {
		return "", fmt.Errorf("read audio from zip: %w", err)
	}
	defer opened.Close()
	destination := filepath.Join(work, "source"+strings.ToLower(filepath.Ext(chosen.Name)))
	return destination, writeFile(destination, io.LimitReader(opened, maxZipBytes))
}

func largestAudio(files []*zip.File) *zip.File {
	var chosen *zip.File
	for _, file := range files {
		if isAudio(file.Name) && (chosen == nil || file.UncompressedSize64 > chosen.UncompressedSize64) {
			chosen = file
		}
	}
	return chosen
}

func writeFile(destination string, source io.Reader) error {
	file, err := os.Create(destination)
	if err != nil {
		return fmt.Errorf("create %s: %w", destination, err)
	}
	defer file.Close()
	if _, err := io.Copy(file, source); err != nil {
		return fmt.Errorf("write %s: %w", destination, err)
	}
	return nil
}

func isAudio(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".egg", ".ogg", ".wav", ".mp3":
		return true
	}
	return false
}

func (i *ingester) stats() IngestStats {
	active := len(i.semaphore)
	i.mu.Lock()
	queued := len(i.inFlight)
	i.mu.Unlock()
	return IngestStats{Active: active, Waiting: max(0, queued-active)}
}
