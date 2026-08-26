package catalogue

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestABeatSaberMapLinksToBeatSaver(t *testing.T) {
	name, url := beatSaber{}.Link(MapRef{BeatSaverID: "b3cf"})
	if name != "BeatSaver" {
		t.Errorf("source name = %q, want BeatSaver", name)
	}
	if url != "https://beatsaver.com/maps/b3cf" {
		t.Errorf("source url = %q, want the beatsaver map page", url)
	}
}

func TestATrackWithNoBeatSaverIDGetsNoLink(t *testing.T) {
	name, url := beatSaber{}.Link(MapRef{})
	if name != "" || url != "" {
		t.Errorf("source = %q %q, want nothing so the breather shows no dead link", name, url)
	}
}

func TestBeatSaverFillsWhatTheSourceLeftOut(t *testing.T) {
	details := BeatSaverMap{
		ID:       "bsid",
		Metadata: BeatSaverDetails{Duration: 200, BPM: 128, SongName: "Ghost", SongSubName: "VIP", SongAuthorName: "Camellia", LevelAuthorName: "Joetastic"},
		Versions: []BeatSaverVersion{{Hash: "cccc", CoverURL: "https://cdn.beatsaver.com/cccc.jpg"}},
	}
	bare := RankedMap{Hash: "CCCC", Title: "Ghost"}.withBeatSaver(details)
	if bare.Duration != 200*time.Second || bare.BPM != 128 || bare.Subtitle != "VIP" || bare.BeatSaverID != "bsid" {
		t.Errorf("filled map = %+v, want the BeatSaver duration, bpm, subtitle and id", bare)
	}
	if bare.Artist != "Camellia" || bare.Mapper != "Joetastic" || bare.CoverURL != "https://cdn.beatsaver.com/cccc.jpg" {
		t.Errorf("filled map = %+v, want the BeatSaver artist, mapper and version cover", bare)
	}

	own := RankedMap{Hash: "CCCC", Title: "Ghost", Artist: "Camellia", Mapper: "Ruckus", Duration: 180 * time.Second, BPM: 130, CoverURL: "https://cdn.other/x.png"}.withBeatSaver(details)
	if own.Duration != 200*time.Second {
		t.Errorf("duration = %s, want the BeatSaver 200s preferred since every source shares that audio", own.Duration)
	}
	if own.Mapper != "Ruckus" || own.BPM != 130 || own.CoverURL != "https://cdn.other/x.png" {
		t.Errorf("filled map = %+v, want the own mapper, bpm and cover first", own)
	}
}

func TestCompleteDropsWhatBeatSaverDoesNotKnow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]BeatSaverMap{
			"aaaa": {ID: "a", Metadata: BeatSaverDetails{Duration: 100}},
			"bbbb": {},
		})
	}))
	defer server.Close()
	beatSaver := NewBeatSaverClient("test", 0)
	beatSaver.baseURL = server.URL

	complete, err := beatSaber{beatSaver}.Complete(context.Background(), []RankedMap{{Hash: "AAAA", Title: "Known"}, {Hash: "BBBB", Title: "Lost"}})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if len(complete) != 1 || complete[0].Title != "Known" || complete[0].Duration != 100*time.Second {
		t.Errorf("complete = %+v, want only the map BeatSaver knows, with its duration filled", complete)
	}
}
