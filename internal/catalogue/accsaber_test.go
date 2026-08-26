package catalogue

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func accSaberFixture() []accSaberRankedDifficulty {
	seven := 7.92
	four := 4.5
	nine := 9.1
	return []accSaberRankedDifficulty{
		{SongHash: "00512E484E7663E0CA811B29C4C320AECE907604", SongName: "My heart i surrender", Difficulty: "EXPERT_PLUS", Complexity: &seven, CategoryCode: "standard_acc", RankedAt: rankedOn(2024, 120)},
		{SongHash: "92c42d1a22dc87ff7761627b40cf01f7dd82c1dd", SongName: "I'm talking to you!", Difficulty: "EXPERT_PLUS", Complexity: &nine, CategoryCode: "tech_acc", RankedAt: rankedOn(2026, 212)},
		{SongHash: "92c42d1a22dc87ff7761627b40cf01f7dd82c1dd", SongName: "I'm talking to you!", Difficulty: "EASY", Complexity: &four, CategoryCode: "true_acc", RankedAt: rankedOn(2026, 200)},
	}
}

func fakeAccSaber(t *testing.T) (*AccSaberClient, *[]string) {
	t.Helper()
	var requests []string
	qualified := 3.3
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		if hash, found := strings.CutPrefix(r.URL.Path, "/maps/hash/"); found {
			json.NewEncoder(w).Encode(accSaberMap{SongHash: hash, Difficulties: []accSaberDifficulty{
				{Difficulty: "EXPERT_PLUS", Status: accSaberRanked, Complexity: ptr(7.92), CategoryID: "b0000000-0000-0000-0000-000000000002"},
				{Difficulty: "HARD", Status: "QUALIFIED", Complexity: &qualified},
				{Difficulty: "NORMAL", Status: accSaberRanked, Complexity: ptr(2.1)},
			}})
			return
		}
		json.NewEncoder(w).Encode(accSaberFixture())
	}))
	t.Cleanup(server.Close)

	client := NewAccSaberClient(nil, "test", 0)
	client.baseURL = server.URL
	return client, &requests
}

func ptr(value float64) *float64 { return &value }

func TestAccSaberGroupsDifficultiesIntoSongs(t *testing.T) {
	client, requests := fakeAccSaber(t)
	seen := collect(t, client, false)
	if len(*requests) != 1 || (*requests)[0] != "/maps/difficulties/all" {
		t.Errorf("requests = %v, want the one flat ranked listing", *requests)
	}
	if len(seen) != 2 {
		t.Fatalf("saw %d songs from 3 difficulties, want 2", len(seen))
	}
	talking := seen[1]
	if talking.Hash != "92c42d1a22dc87ff7761627b40cf01f7dd82c1dd" || talking.ExternalID != talking.Hash || talking.Title != "I'm talking to you!" {
		t.Errorf("song = %+v, want the hash as its id and the AccSaber title", talking)
	}
	if len(talking.Difficulties) != 2 || talking.Difficulties[0].Name != "Easy" || talking.Difficulties[1].Name != "Expert+" {
		t.Errorf("difficulties = %+v, want Easy then Expert+ with AccSaber's names normalised", talking.Difficulties)
	}
	if talking.Difficulties[0].Category != "true_acc" || talking.Difficulties[1].Category != "tech_acc" {
		t.Errorf("categories = %q and %q, want each difficulty's own category kept", talking.Difficulties[0].Category, talking.Difficulties[1].Category)
	}
	if got := talking.RankedAt(); got == nil || !got.Equal(*rankedOn(2026, 200)) {
		t.Errorf("ranked at = %v, want the earliest difficulty", got)
	}
	if seen[0].Hash != strings.ToLower("00512E484E7663E0CA811B29C4C320AECE907604") {
		t.Errorf("hash = %q, want it lowercased", seen[0].Hash)
	}
	if got := ratingLabel(seen[0].Difficulties); got != "Expert+: 7.92" {
		t.Errorf("label = %q", got)
	}
}

func TestAccSaberNewestFirstSortsByRankedDate(t *testing.T) {
	client, _ := fakeAccSaber(t)
	seen := collect(t, client, true)
	if len(seen) != 2 || seen[0].Title != "I'm talking to you!" {
		t.Errorf("newest first = %+v, want the 2026 song ahead of the 2024 one", seen)
	}
	var visits int
	err := client.EachRanked(context.Background(), true, func(page []RankedMap) (bool, error) {
		visits++
		return false, nil
	})
	if err != nil || visits != 1 {
		t.Errorf("visits = %d err %v, want exactly one page since the listing is not paged", visits, err)
	}
}

func TestAccSaberRatingReadsByHashAndKeepsRankedOnly(t *testing.T) {
	client, requests := fakeAccSaber(t)
	found, err := client.Rating(context.Background(), MapRef{Hash: "ABCDEF"})
	if err != nil {
		t.Fatalf("Rating: %v", err)
	}
	if (*requests)[0] != "/maps/hash/abcdef" {
		t.Errorf("fetched %q, want the lowercase hash route", (*requests)[0])
	}
	if got := ratingLabel(found); got != "Normal: 2.10, Expert+: 7.92" {
		t.Errorf("label = %q, want the qualified difficulty left out", got)
	}
}

func TestUnixTimeTreatsZeroAsUnknown(t *testing.T) {
	if unixTime(0) != nil {
		t.Error("a zero timestamp is BeatLeader saying it does not know, not 1970")
	}
	if got := unixTime(1787307019); got == nil || !got.Equal(time.Unix(1787307019, 0)) {
		t.Errorf("unixTime = %v", got)
	}
}
