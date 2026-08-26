package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func rankedMap(id int, ranked bool) ScoreSaberMap {
	status := "UNRANKED"
	if ranked {
		status = rankedStatus
	}
	return ScoreSaberMap{
		ID:              json.Number(strconv.Itoa(id)),
		Hash:            fmt.Sprintf("%040X", id),
		BeatSaverID:     fmt.Sprintf("bs%d", id),
		SongName:        fmt.Sprintf("Song %d", id),
		SongAuthorName:  fmt.Sprintf("Artist %d", id%3),
		LevelAuthorName: fmt.Sprintf("Mapper %d", id%2),
		BPM:             180,
		Leaderboards: []scoreSaberLeaderboard{
			{Difficulty: 7, Realm: scoreSaberRealm{LeaderboardStatus: status, Stars: 6.1, RankedAt: rankedOn(2025, id)}},
			{Difficulty: 9, Realm: scoreSaberRealm{LeaderboardStatus: status, Stars: 8.5, RankedAt: rankedOn(2026, id)}},
		},
	}
}

func fakeScoreSaber(t *testing.T, catalogue []ScoreSaberMap, pageSize int) (*ScoreSaberClient, *int) {
	t.Helper()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		start := min((page-1)*pageSize, len(catalogue))
		end := min(start+pageSize, len(catalogue))
		totalPages := (len(catalogue) + pageSize - 1) / pageSize
		json.NewEncoder(w).Encode(scoreSaberPage{
			Data:     catalogue[start:end],
			Metadata: scoreSaberMetadata{Page: page, TotalItems: len(catalogue), TotalPages: totalPages},
		})
	}))
	t.Cleanup(server.Close)

	client := NewScoreSaberClient(nil, "test", 0)
	client.baseURL = server.URL
	return client, &requests
}

func collect(t *testing.T, source RankedSource, newestFirst bool) []RankedMap {
	t.Helper()
	var seen []RankedMap
	err := source.EachRanked(context.Background(), newestFirst, func(page []RankedMap) (bool, error) {
		seen = append(seen, page...)
		return true, nil
	})
	if err != nil {
		t.Fatalf("EachRanked: %v", err)
	}
	return seen
}

func TestScoreSaberPagesUntilTotalPagesFromResponse(t *testing.T) {
	var catalogue []ScoreSaberMap
	for i := 1; i <= 250; i++ {
		catalogue = append(catalogue, rankedMap(i, true))
	}
	client, requests := fakeScoreSaber(t, catalogue, 100)

	seen := collect(t, client, false)
	if len(seen) != 250 {
		t.Errorf("saw %d maps, want 250", len(seen))
	}
	if *requests != 3 {
		t.Errorf("made %d requests, want 3 (paging must follow totalPages, not a fixed count)", *requests)
	}
}

func TestScoreSaberPageCountFollowsAChangingCatalogue(t *testing.T) {
	for _, size := range []int{1, 99, 100, 101, 2099} {
		var catalogue []ScoreSaberMap
		for i := 1; i <= size; i++ {
			catalogue = append(catalogue, rankedMap(i, true))
		}
		client, requests := fakeScoreSaber(t, catalogue, 100)

		seen := len(collect(t, client, false))
		want := (size + 99) / 100
		if seen != size || *requests != want {
			t.Errorf("catalogue of %d: saw %d maps in %d requests, want %d in %d", size, seen, *requests, size, want)
		}
	}
}

func TestScoreSaberDropsMapsWithNoRankedLeaderboard(t *testing.T) {
	page := []ScoreSaberMap{rankedMap(1, true), rankedMap(2, false), rankedMap(3, true)}
	ranked := rankedMaps(page)
	if len(ranked) != 2 {
		t.Fatalf("kept %d maps, want 2", len(ranked))
	}
	if ranked[0].ExternalID != "1" || ranked[1].ExternalID != "3" {
		t.Errorf("kept %s and %s, want 1 and 3", ranked[0].ExternalID, ranked[1].ExternalID)
	}
	if ranked[0].Title != "Song 1" || ranked[0].Mapper != "Mapper 1" || ranked[0].BeatSaverID != "bs1" {
		t.Errorf("converted map = %+v, want the ScoreSaber names carried over", ranked[0])
	}
}

func TestIncrementalStopsAtFirstFullyKnownPage(t *testing.T) {
	var catalogue []ScoreSaberMap
	for i := 1; i <= 300; i++ {
		catalogue = append(catalogue, rankedMap(i, true))
	}
	client, requests := fakeScoreSaber(t, catalogue, 100)

	known := map[string]struct{}{}
	for i := 101; i <= 300; i++ {
		known[strconv.Itoa(i)] = struct{}{}
	}

	var fresh []RankedMap
	err := client.EachRanked(context.Background(), true, func(page []RankedMap) (bool, error) {
		newOnes := unknownOnly(page, known)
		fresh = append(fresh, newOnes...)
		return len(newOnes) > 0, nil
	})
	if err != nil {
		t.Fatalf("EachRanked: %v", err)
	}
	if len(fresh) != 100 {
		t.Errorf("found %d new maps, want 100", len(fresh))
	}
	if *requests != 2 {
		t.Errorf("made %d requests, want 2 (must stop at the first page with nothing new)", *requests)
	}
}

func rankedOn(year, day int) *time.Time {
	moment := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, day)
	return &moment
}

func TestRankedAtTakesTheEarliestRankedLeaderboard(t *testing.T) {
	m, ok := rankedMap(5, true).ranked()
	if !ok {
		t.Fatal("a ranked map must convert")
	}
	got := m.RankedAt()
	if got == nil {
		t.Fatal("ranked map reported no ranked date")
	}
	if got.Year() != 2025 {
		t.Errorf("ranked date = %v, want the earliest of its ranked leaderboards (2025)", got)
	}
	if _, ok := rankedMap(6, false).ranked(); ok {
		t.Error("an unranked map must not convert at all")
	}
}

func TestRankedAtRejectsUpstreamEpochNoise(t *testing.T) {
	epochish := time.Date(1970, time.January, 1, 0, 1, 21, 0, time.UTC)
	m := rankedMap(1, true)
	m.Leaderboards = []scoreSaberLeaderboard{
		{Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, RankedAt: &epochish}},
	}
	converted, _ := m.ranked()
	if got := converted.RankedAt(); got != nil {
		t.Errorf("ranked date = %v, want nil since ScoreSaber sends epoch-adjacent noise for some maps", got)
	}

	real := time.Date(2021, time.March, 4, 0, 0, 0, 0, time.UTC)
	m.Leaderboards = append(m.Leaderboards, scoreSaberLeaderboard{
		Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, RankedAt: &real},
	})
	converted, _ = m.ranked()
	got := converted.RankedAt()
	if got == nil || !got.Equal(real) {
		t.Errorf("ranked date = %v, want the one plausible value %v", got, real)
	}
}

func TestRankedDifficultiesNameEachOne(t *testing.T) {
	m := ScoreSaberMap{Leaderboards: []scoreSaberLeaderboard{
		{Difficulty: 7, RawDifficulty: "_Expert_SoloStandard", Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, Stars: 7.51}},
		{Difficulty: 5, RawDifficulty: "_Hard_SoloStandard", Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, Stars: 5.36}},
		{Difficulty: 9, RawDifficulty: "_ExpertPlus_SoloLightshow", Realm: scoreSaberRealm{LeaderboardStatus: "UNRANKED", Stars: 0}},
		{Difficulty: 9, RawDifficulty: "_ExpertPlus_SoloStandard", Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, Stars: 10.36}},
	}}

	found := m.rankedDifficulties()
	if len(found) != 3 {
		t.Fatalf("listed %d difficulties, want the 3 ranked ones: %+v", len(found), found)
	}
	if found[0].Name != "Hard" || found[1].Name != "Expert" || found[2].Name != "Expert+" {
		t.Errorf("names = %q %q %q, want them easiest first", found[0].Name, found[1].Name, found[2].Name)
	}
	if got := ratingLabel(found); got != "Hard: 5.36, Expert: 7.51, Expert+: 10.36" {
		t.Errorf("label = %q", got)
	}
}

func TestRatingLabelHandlesOneDifficultyAndNone(t *testing.T) {
	single := ScoreSaberMap{Leaderboards: []scoreSaberLeaderboard{
		{Difficulty: 9, RawDifficulty: "_ExpertPlus_SoloStandard", Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, Stars: 8.2}},
	}}
	if got := ratingLabel(single.rankedDifficulties()); got != "Expert+: 8.20" {
		t.Errorf("single difficulty label = %q", got)
	}

	unrated := ScoreSaberMap{Leaderboards: []scoreSaberLeaderboard{
		{Difficulty: 5, RawDifficulty: "_Hard_SoloStandard", Realm: scoreSaberRealm{LeaderboardStatus: rankedStatus, Stars: 0}},
	}}
	if got := ratingLabel(unrated.rankedDifficulties()); got != "" {
		t.Errorf("zero-star label = %q, want nothing so no hint is offered", got)
	}
}

func TestDifficultyNameFallsBackToTheNumber(t *testing.T) {
	if _, got := scoreSaberDifficulty(scoreSaberLeaderboard{Difficulty: 3, RawDifficulty: ""}); got != "Normal" {
		t.Errorf("name = %q, want Normal from the numeric difficulty", got)
	}
	if _, got := scoreSaberDifficulty(scoreSaberLeaderboard{Difficulty: 42}); got != "Unknown" {
		t.Errorf("name = %q, want Unknown for a difficulty we do not recognise", got)
	}
	if order, got := scoreSaberDifficulty(scoreSaberLeaderboard{Difficulty: 1, RawDifficulty: "_ExpertPlus_SoloStandard"}); got != "Expert+" || order != 9 {
		t.Errorf("name = %q order %d, want the raw name to win over the number", got, order)
	}
}

func TestScoreSaberRatingReadsOneMapLive(t *testing.T) {
	requested := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = r.URL.Path
		json.NewEncoder(w).Encode(rankedMap(12, true))
	}))
	t.Cleanup(server.Close)
	client := NewScoreSaberClient(nil, "test", 0)
	client.baseURL = server.URL

	found, err := client.Rating(context.Background(), MapRef{Hash: "abc", ExternalID: "12"})
	if err != nil {
		t.Fatalf("Rating: %v", err)
	}
	if requested != "/maps/12" {
		t.Errorf("fetched %q, want the map by its ScoreSaber id", requested)
	}
	if got := ratingLabel(found); got != "Expert: 6.10, Expert+: 8.50" {
		t.Errorf("label = %q", got)
	}
	if _, err := client.Rating(context.Background(), MapRef{Hash: "abc"}); err == nil {
		t.Error("a track with no ScoreSaber id cannot be rated and must say so")
	}
}
