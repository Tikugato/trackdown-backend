package audio

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractAudioPicksTheSongOverHitsounds(t *testing.T) {
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, file := range []struct {
		name string
		size int
	}{{"soft-hitnormal.wav", 200}, {"map.osu", 900}, {"audio.mp3", 5000}, {"drum-hitclap.wav", 300}} {
		entry, err := writer.Create(file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(make([]byte, file.size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	archive := filepath.Join(work, "set.osz")
	if err := os.WriteFile(archive, buffer.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	extracted, err := extractAudio(archive, work)
	if err != nil {
		t.Fatalf("extractAudio: %v", err)
	}
	info, err := os.Stat(extracted)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(extracted) != ".mp3" || info.Size() != 5000 {
		t.Errorf("extracted %s (%d bytes), want the 5000 byte mp3, not a hitsound that happened to come first", extracted, info.Size())
	}
}
