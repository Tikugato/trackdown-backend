package audio

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tikugato/trackdown-backend/internal/media"
)

const hiddenTitle = "SECRET SONG NAME"

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not on PATH")
	}
}

func makeSourceOgg(t *testing.T, path string, seconds int) {
	t.Helper()
	err := media.Run(context.Background(),
		"-f", "lavfi", "-i", "sine=frequency=440:duration="+itoa(seconds),
		"-c:a", "libvorbis", "-metadata", "title="+hiddenTitle,
		"-y", path)
	if err != nil {
		t.Fatalf("build source audio: %v", err)
	}
}

func itoa(value int) string {
	return string(rune('0'+value/10)) + string(rune('0'+value%10))
}

func zipWithAudio(t *testing.T, oggPath string) []byte {
	t.Helper()
	raw, err := os.ReadFile(oggPath)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range map[string][]byte{"Info.dat": []byte(`{"_songFilename":"song.egg"}`), "song.egg": raw} {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

type urlResolver struct{ url string }

func (r urlResolver) DownloadURL(context.Context, string) (string, error) { return r.url, nil }

func (urlResolver) Retained() bool { return true }

func tagsOf(t *testing.T, path string) map[string]string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var probed struct {
		Format struct {
			Tags map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			Tags map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &probed); err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for key, value := range probed.Format.Tags {
		tags[key] = value
	}
	for _, stream := range probed.Streams {
		for key, value := range stream.Tags {
			tags[key] = value
		}
	}
	delete(tags, "encoder")
	return tags
}

func TestIngestStripsMetadataAndClipStaysInMemory(t *testing.T) {
	requireFFmpeg(t)
	ctx := context.Background()

	work := t.TempDir()
	source := filepath.Join(work, "source.ogg")
	makeSourceOgg(t, source, 30)
	if tags := tagsOf(t, source); tags["title"] != hiddenTitle {
		t.Fatalf("source audio should carry the title, got %v", tags)
	}
	archive := zipWithAudio(t, source)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	}))
	defer server.Close()

	cache := t.TempDir()
	store, err := NewStore(testConfig(cache, 1<<30), map[string]Resolver{testSource: urlResolver{server.URL}}, newRecorder(), quietLog())
	if err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	clip, err := store.Clip(ctx, testSource, "AAAA1111", 5*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("first clip: %v", err)
	}
	cold := time.Since(started)

	if len(clip) == 0 {
		t.Fatal("first clip returned no bytes")
	}
	if !bytes.HasPrefix(clip, []byte("OggS")) {
		t.Errorf("clip is not an Ogg stream, starts with %q", clip[:min(4, len(clip))])
	}

	cachedPath := store.retained.pathFor("aaaa1111")
	if tags := tagsOf(t, cachedPath); tags["title"] != "" {
		t.Errorf("cached audio still carries metadata: %v", tags)
	}

	before := listing(t, cache)
	started = time.Now()
	again, err := store.Clip(ctx, testSource, "AAAA1111", 12*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("second clip: %v", err)
	}
	warm := time.Since(started)

	if len(again) == 0 {
		t.Fatal("second clip returned no bytes")
	}
	after := listing(t, cache)
	if len(before) != len(after) {
		t.Errorf("cutting a clip changed the cache directory: %v then %v", before, after)
	}
	for _, name := range after {
		if filepath.Ext(name) != ".opus" {
			t.Errorf("unexpected file left on disk: %s", name)
		}
	}
	if warm > 100*time.Millisecond {
		t.Errorf("cached clip took %v, the exit criteria is under 100ms", warm)
	}
	t.Logf("cold clip %v, warm clip %v, clip bytes %d, cached bytes %d", cold.Round(time.Millisecond), warm.Round(time.Millisecond), len(again), store.Stats().Bytes)
}

func listing(t *testing.T, dir string) []string {
	t.Helper()
	found, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range found {
		if !file.IsDir() {
			names = append(names, file.Name())
		}
	}
	return names
}

func TestClipIsCutOnceAndHeldForTheRound(t *testing.T) {
	requireFFmpeg(t)
	ctx := context.Background()

	work := t.TempDir()
	source := filepath.Join(work, "source.ogg")
	makeSourceOgg(t, source, 30)
	archive := zipWithAudio(t, source)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	}))
	defer server.Close()

	store, err := NewStore(testConfig(t.TempDir(), 1<<30), map[string]Resolver{testSource: urlResolver{server.URL}}, newRecorder(), quietLog())
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Clip(ctx, testSource, "AAAA1111", 5*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("first clip: %v", err)
	}
	second, err := store.Clip(ctx, testSource, "AAAA1111", 5*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("second clip: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Error("two players fetching the same round's clip got different bytes, it should be cut once and held")
	}

	elsewhere, err := store.Clip(ctx, testSource, "AAAA1111", 12*time.Second, 5*time.Second)
	if err != nil {
		t.Fatalf("clip at another offset: %v", err)
	}
	if bytes.Equal(first, elsewhere) {
		t.Error("a different offset returned the same bytes")
	}
}

func decodedLength(t *testing.T, clip []byte) time.Duration {
	t.Helper()
	pcm, err := media.Pipe(context.Background(), clip, "-i", "pipe:0", "-f", "s16le", "-ac", "1", "-ar", "48000", "pipe:1")
	if err != nil {
		t.Fatalf("decode clip: %v", err)
	}
	return time.Duration(len(pcm)/2) * time.Second / 48000
}

func TestClipIsCutToTheRequestedLength(t *testing.T) {
	requireFFmpeg(t)
	ctx := context.Background()

	source := filepath.Join(t.TempDir(), "source.ogg")
	makeSourceOgg(t, source, 30)
	archive := zipWithAudio(t, source)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	}))
	defer server.Close()

	store, err := NewStore(testConfig(t.TempDir(), 1<<30), map[string]Resolver{testSource: urlResolver{server.URL}}, newRecorder(), quietLog())
	if err != nil {
		t.Fatal(err)
	}

	wanted := 100 * time.Millisecond
	for step := range 20 {
		offset := 3*time.Second + time.Duration(step)*730*time.Millisecond
		clip, err := store.Clip(ctx, testSource, "AAAA1111", offset, wanted)
		if err != nil {
			t.Fatalf("clip at %s: %v", offset, err)
		}
		if got := decodedLength(t, clip); got > wanted+40*time.Millisecond {
			t.Errorf("clip at %s decodes to %s, want about %s", offset, got, wanted)
		}
	}
}
