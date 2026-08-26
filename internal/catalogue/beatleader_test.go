package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func beatLeaderFixture(id int) beatLeaderMap {
	stars := 9.5 + float64(id%3)
	hard := 4.2
	return beatLeaderMap{
		ID:         fmt.Sprintf("bl%d", id),
		Hash:       fmt.Sprintf("%040x", id),
		Name:       fmt.Sprintf("Track %d", id),
		Author:     "Camellia",
		Mapper:     "Joetastic",
		CoverImage: "https://cdn.beatsaver.com/cover.jpg",
		BPM:        200,
		Duration:   257,
		Difficulties: []beatLeaderDifficulty{
			{DifficultyName: "ExpertPlus", ModeName: "Standard", Status: beatLeaderRankedStatus, Stars: &stars, RankedTime: 1787307019},
			{DifficultyName: "Hard", ModeName: "Standard", Status: beatLeaderRankedStatus, Stars: &hard, RankedTime: 1786712172},
			{DifficultyName: "Expert", ModeName: "Standard", Status: 0, Stars: nil, RankedTime: 0},
			{DifficultyName: "ExpertPlus", ModeName: "Legacy", Status: 0, Stars: nil, RankedTime: 0},
		},
	}
}

func fakeBeatLeader(t *testing.T, catalogue []beatLeaderMap) (*BeatLeaderClient, *[]string) {
	t.Helper()
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		if hash, found := strings.CutPrefix(r.URL.Path, "/map/hash/"); found {
			for _, m := range catalogue {
				if m.Hash == hash {
					json.NewEncoder(w).Encode(m)
					return
				}
			}
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		start := min((page-1)*count, len(catalogue))
		end := min(start+count, len(catalogue))
		json.NewEncoder(w).Encode(beatLeaderPage{
			Data:     catalogue[start:end],
			Metadata: beatLeaderMetadata{ItemsPerPage: count, Page: page, Total: len(catalogue)},
		})
	}))
	t.Cleanup(server.Close)

	client := NewBeatLeaderClient(nil, "test", 0)
	client.baseURL = server.URL
	return client, &requests
}

func TestBeatLeaderPagesByTotalAndAsksForRankedNewestFirst(t *testing.T) {
	var catalogue []beatLeaderMap
	for i := 1; i <= 1100; i++ {
		catalogue = append(catalogue, beatLeaderFixture(i))
	}
	client, requests := fakeBeatLeader(t, catalogue)

	seen := collect(t, client, true)
	if len(seen) != 1100 {
		t.Errorf("saw %d maps, want 1100", len(seen))
	}
	if len(*requests) != 3 {
		t.Fatalf("made %d requests, want 3 pages of 500", len(*requests))
	}
	first := (*requests)[0]
	for _, want := range []string{"type=ranked", "sortBy=timestamp", "order=desc", "count=500", "page=1"} {
		if !strings.Contains(first, want) {
			t.Errorf("first request %q lacks %s", first, want)
		}
	}
}

func TestBeatLeaderKeepsOnlyRankedStandardDifficulties(t *testing.T) {
	converted, ok := beatLeaderFixture(4).ranked()
	if !ok {
		t.Fatal("a map with ranked difficulties must convert")
	}
	if converted.ExternalID != "bl4" || converted.Title != "Track 4" || converted.Artist != "Camellia" || converted.Mapper != "Joetastic" {
		t.Errorf("converted = %+v, want BeatLeader's own names and id", converted)
	}
	if converted.Duration != 257*time.Second || converted.BPM != 200 {
		t.Errorf("duration %v bpm %v, want 257s from BeatLeader's seconds and 200", converted.Duration, converted.BPM)
	}
	if len(converted.Difficulties) != 2 {
		t.Fatalf("kept %d difficulties, want the 2 ranked ones: %+v", len(converted.Difficulties), converted.Difficulties)
	}
	if converted.Difficulties[0].Name != "Hard" || converted.Difficulties[1].Name != "Expert+" {
		t.Errorf("difficulties = %q then %q, want easiest first", converted.Difficulties[0].Name, converted.Difficulties[1].Name)
	}
	if got := converted.RankedAt(); got == nil || got.Unix() != 1786712172 {
		t.Errorf("ranked at = %v, want the earliest ranked difficulty's time", got)
	}
	if got := ratingLabel(converted.Difficulties); got != "Hard: 4.20, Expert+: 10.50" {
		t.Errorf("label = %q", got)
	}

	unranked := beatLeaderFixture(5)
	unranked.Difficulties = unranked.Difficulties[2:]
	if _, ok := unranked.ranked(); ok {
		t.Error("a map with no ranked difficulty must be dropped")
	}
}

func TestBeatLeaderRatingReadsByHash(t *testing.T) {
	client, requests := fakeBeatLeader(t, []beatLeaderMap{beatLeaderFixture(9)})
	found, err := client.Rating(context.Background(), MapRef{Hash: fmt.Sprintf("%040x", 9), ExternalID: "bl9"})
	if err != nil {
		t.Fatalf("Rating: %v", err)
	}
	if (*requests)[0] != "/map/hash/"+fmt.Sprintf("%040x", 9) {
		t.Errorf("fetched %q, want the map by hash", (*requests)[0])
	}
	if got := ratingLabel(found); got != "Hard: 4.20, Expert+: 9.50" {
		t.Errorf("label = %q", got)
	}
}
