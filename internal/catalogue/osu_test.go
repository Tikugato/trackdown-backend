package catalogue

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const osuFixtureToken = "t0k3n"

func osuSet(id int64, title, unicode, status string, ratings ...float64) osuBeatmapset {
	ranked := time.Date(2024, time.March, 9, 12, 0, 0, 0, time.UTC)
	set := osuBeatmapset{
		ID: id, Artist: "Camellia", ArtistUnicode: "かめりあ", Title: title, TitleUnicode: unicode, Creator: "Kroytz", BPM: 200,
		Covers:     map[string]string{"cover": "https://assets.ppy.sh/beatmaps/1/covers/cover.jpg", "list@2x": "https://assets.ppy.sh/beatmaps/1/covers/list@2x.jpg"},
		RankedDate: &ranked,
	}
	for i, rating := range ratings {
		set.Beatmaps = append(set.Beatmaps, osuBeatmap{Version: "Diff " + string(rune('A'+i)), Status: status, DifficultyRating: rating, TotalLength: int64(100 + 10*i)})
	}
	return set
}

type osuFixture struct {
	client *OsuClient
	grants atomic.Int64
	pages  atomic.Int64
}

func osuFake(t *testing.T) *osuFixture {
	t.Helper()
	fixture := &osuFixture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			fixture.grants.Add(1)
			if r.FormValue("grant_type") != "client_credentials" || r.FormValue("scope") != "public" || r.FormValue("client_id") != "id" {
				t.Errorf("token request form = %v, want a public client_credentials grant for the app", r.Form)
			}
			json.NewEncoder(w).Encode(osuGrant{AccessToken: osuFixtureToken, ExpiresIn: 86400})
		case strings.HasPrefix(r.URL.Path, "/api/v2/beatmapsets/search"):
			fixture.pages.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+osuFixtureToken {
				t.Errorf("search sent Authorization %q, want the granted bearer token", r.Header.Get("Authorization"))
			}
			json.NewEncoder(w).Encode(osuSearchFixture(r.URL.Query().Get("s"), r.URL.Query().Get("sort"), r.URL.Query().Get("cursor_string")))
		case r.URL.Path == "/api/v2/beatmapsets/42":
			json.NewEncoder(w).Encode(osuSet(42, "Ghost", "Ghost", "ranked", 5.5, 2.1, 7.9))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := NewOsuClient("id", "secret", "test")
	client.client.minInterval = 0
	client.baseURL = server.URL + "/api/v2"
	client.token.url = server.URL + "/oauth/token"
	fixture.client = client
	return fixture
}

func osuSearchFixture(status, sort, cursor string) osuSearchPage {
	switch {
	case status == "ranked" && cursor == "":
		return osuSearchPage{Beatmapsets: []osuBeatmapset{osuSet(1, "Exit This Earth's Atomosphere", "Exit This Earth's Atomosphere", "ranked", 6.2, 3.1)}, CursorString: sort}
	case status == "ranked":
		return osuSearchPage{Beatmapsets: []osuBeatmapset{osuSet(2, "Crystallized", "クリスタライズ", "approved", 4.4)}}
	case status == "loved":
		return osuSearchPage{Beatmapsets: []osuBeatmapset{osuSet(3, "GHOST", "GHOST", "loved", 8.8), osuSet(4, "Graveyard", "Graveyard", "graveyard", 1.0)}}
	}
	return osuSearchPage{}
}

func collectOsu(t *testing.T, client *OsuClient, newestFirst bool) []RankedMap {
	t.Helper()
	var found []RankedMap
	err := client.EachRanked(context.Background(), newestFirst, func(page []RankedMap) (bool, error) {
		found = append(found, page...)
		return true, nil
	})
	if err != nil {
		t.Fatalf("EachRanked: %v", err)
	}
	return found
}

func TestOsuWalksRankedThenLovedWithOneToken(t *testing.T) {
	fixture := osuFake(t)
	found := collectOsu(t, fixture.client, false)

	if len(found) != 3 {
		t.Fatalf("found %d maps, want the two ranked pages and the one loved set", len(found))
	}
	if found[0].ExternalID != "1" || found[1].ExternalID != "2" || found[2].ExternalID != "3" {
		t.Errorf("order = %s %s %s, want ranked pages first then loved", found[0].ExternalID, found[1].ExternalID, found[2].ExternalID)
	}
	if fixture.grants.Load() != 1 {
		t.Errorf("fetched %d tokens across three pages, want 1", fixture.grants.Load())
	}
	if fixture.pages.Load() != 3 {
		t.Errorf("fetched %d pages, want 3 (two ranked, one loved, none past an empty cursor)", fixture.pages.Load())
	}
}

func TestOsuMapsCarryWhatTheGameNeeds(t *testing.T) {
	found := collectOsu(t, osuFake(t).client, false)
	first := found[0]

	if first.Hash != "1" || first.Title != "Exit This Earth's Atomosphere" || first.Artist != "Camellia" || first.Mapper != "Kroytz" {
		t.Errorf("map = %+v, want the set id as the audio key with title, artist and creator", first)
	}
	if first.Duration != 110*time.Second || first.BPM != 200 || first.CoverURL != "https://assets.ppy.sh/beatmaps/1/covers/list@2x.jpg" {
		t.Errorf("map = %+v, want the longest beatmap length, the set bpm and the square cover", first)
	}
	if len(first.Difficulties) != 2 || first.Difficulties[0].Rating != 3.1 || first.Difficulties[0].Order != 1 || first.Difficulties[1].Name != "Diff A" {
		t.Errorf("difficulties = %+v, want them ordered by stars with the version as the name", first.Difficulties)
	}
	if first.Difficulties[0].Category != "ranked" || first.RankedAt() == nil {
		t.Errorf("difficulties = %+v, want the ranked category and the ranked date", first.Difficulties)
	}
	if len(first.AlsoKnownAs) != 0 {
		t.Errorf("a title equal to its unicode form gained aliases %v", first.AlsoKnownAs)
	}
	if found[1].Difficulties[0].Category != "ranked" || len(found[1].AlsoKnownAs) != 1 || found[1].AlsoKnownAs[0] != "クリスタライズ" {
		t.Errorf("approved set = %+v, want it filed as ranked with the unicode title as an alias", found[1])
	}
	if found[2].Difficulties[0].Category != "loved" {
		t.Errorf("loved set = %+v, want the loved category", found[2])
	}
}

func TestOsuIncrementalStopsEachStatusOnItsOwn(t *testing.T) {
	fixture := osuFake(t)
	var seen []string
	err := fixture.client.EachRanked(context.Background(), true, func(page []RankedMap) (bool, error) {
		for _, m := range page {
			seen = append(seen, m.ExternalID)
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("EachRanked: %v", err)
	}
	if strings.Join(seen, ",") != "1,3" {
		t.Errorf("seen %v, want the newest ranked page and then the newest loved page, nothing deeper", seen)
	}
}

func TestOsuRatingIsLiveAndSortedByStars(t *testing.T) {
	difficulties, err := osuFake(t).client.Rating(context.Background(), MapRef{Hash: "42", ExternalID: "42"})
	if err != nil {
		t.Fatalf("Rating: %v", err)
	}
	if len(difficulties) != 3 || difficulties[0].Rating != 2.1 || difficulties[2].Rating != 7.9 {
		t.Errorf("difficulties = %+v, want three sorted by stars", difficulties)
	}
}

func TestOsuAudioPassesThroughOsuDirect(t *testing.T) {
	client := NewOsuClient("id", "secret", "test")
	upstream := client.Audio()
	url, err := upstream.DownloadURL(context.Background(), "12345")
	if err != nil || url != "https://osu.direct/api/d/12345?noVideo=1" {
		t.Errorf("download url = %q %v, want the osu.direct set download without video", url, err)
	}
	if upstream.Retained() {
		t.Error("osu audio must not be retained, the catalogue is far too big to keep")
	}
	name, link := client.Link(MapRef{ExternalID: "12345"})
	if name != "osu!" || link != "https://osu.ppy.sh/beatmapsets/12345" {
		t.Errorf("link = %q %q, want the beatmapset page on osu!", name, link)
	}
}
