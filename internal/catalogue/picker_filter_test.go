package catalogue

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func filteredCatalogue() []RankedMap {
	low := testMap(1)
	low.Title = "Low"
	low.Mapper = "Aquaflee"
	low.Artist = "Camellia"
	low.Difficulties = []Difficulty{{Order: 5, Name: "Hard", Category: "true_acc", Rating: 3.2, RankedAt: rankedOn(2023, 10)}}

	mid := testMap(2)
	mid.Title = "Mid"
	mid.Mapper = "Aquaflee & Joetastic"
	mid.Artist = "Camellia"
	mid.Difficulties = []Difficulty{{Order: 9, Name: "Expert+", Category: "standard_acc", Rating: 6.5, RankedAt: rankedOn(2024, 10)}}

	high := testMap(3)
	high.Title = "High"
	high.Mapper = "Joetastic"
	high.Artist = "t+pazolite"
	high.Difficulties = []Difficulty{
		{Order: 7, Name: "Expert", Category: "tech_acc", Rating: 7.0, RankedAt: rankedOn(2025, 10)},
		{Order: 9, Name: "Expert+", Category: "tech_acc", Rating: 9.8, RankedAt: rankedOn(2025, 10)},
	}
	return []RankedMap{low, mid, high}
}

func filteredPool(t *testing.T) (*pgxpool.Pool, *Picker, string) {
	t.Helper()
	return syncedPool(t, filteredCatalogue())
}

func syncedPool(t *testing.T, catalogue []RankedMap) (*pgxpool.Pool, *Picker, string) {
	t.Helper()
	pool := testPool(t)
	source := &fakeSource{kind: "accsaber", maps: &catalogue, pageSize: 100}
	if _, err := syncerFor(t, pool, source).Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var poolID string
	if err := pool.QueryRow(context.Background(), `SELECT id FROM pool WHERE slug = 'accsaber-ranked'`).Scan(&poolID); err != nil {
		t.Fatal(err)
	}
	return pool, NewPicker(pool, []RankedSource{source}, nil), poolID
}

func titlesDrawn(t *testing.T, picker *Picker, picks []lobby.PoolPick) []string {
	t.Helper()
	tracks, err := picker.Pick(context.Background(), picks, 10, "seed")
	if err != nil {
		if strings.Contains(err.Error(), "no playable songs") {
			return nil
		}
		t.Fatalf("pick: %v", err)
	}
	titles := make([]string, 0, len(tracks))
	for _, track := range tracks {
		titles = append(titles, track.Objective.Reveal().Title)
	}
	slices.Sort(titles)
	return titles
}

func TestFiltersNarrowTheDraw(t *testing.T) {
	_, picker, poolID := filteredPool(t)
	four, seven, ten := 4.0, 7.0, 10.0

	cases := map[string]struct {
		filter lobby.PoolFilter
		want   string
	}{
		"no filter":            {lobby.PoolFilter{}, "High,Low,Mid"},
		"rating floor":         {lobby.PoolFilter{RatingMin: &four}, "High,Mid"},
		"rating window":        {lobby.PoolFilter{RatingMin: &seven, RatingMax: &ten}, "High"},
		"any difficulty fits":  {lobby.PoolFilter{RatingMax: &seven}, "High,Low,Mid"},
		"category":             {lobby.PoolFilter{Categories: []string{"true_acc", "tech_acc"}}, "High,Low"},
		"category and rating":  {lobby.PoolFilter{Categories: []string{"tech_acc"}, RatingMax: &seven}, "High"},
		"ranked from":          {lobby.PoolFilter{RankedFrom: "2024-01-01"}, "High,Mid"},
		"ranked to":            {lobby.PoolFilter{RankedTo: "2024-12-31"}, "Low,Mid"},
		"show mapper any":      {lobby.PoolFilter{Mappers: lobby.NameFilter{Show: []string{"aquaflee", "nobody"}}}, "Low,Mid"},
		"show mapper all":      {lobby.PoolFilter{Mappers: lobby.NameFilter{Show: []string{"aquaflee", "joetastic"}, ShowAll: true}}, "Mid"},
		"hide mapper any":      {lobby.PoolFilter{Mappers: lobby.NameFilter{Hide: []string{"aqua"}}}, "High"},
		"hide mapper all":      {lobby.PoolFilter{Mappers: lobby.NameFilter{Hide: []string{"aquaflee", "joetastic"}, HideAll: true}}, "High,Low"},
		"show artist":          {lobby.PoolFilter{Artists: lobby.NameFilter{Show: []string{"pazolite"}}}, "High"},
		"hide artist":          {lobby.PoolFilter{Artists: lobby.NameFilter{Hide: []string{"camellia"}}}, "High"},
		"like escapes":         {lobby.PoolFilter{Mappers: lobby.NameFilter{Show: []string{"100%"}}}, ""},
		"nothing matches":      {lobby.PoolFilter{RatingMin: &ten}, ""},
		"mapper and rating":    {lobby.PoolFilter{Mappers: lobby.NameFilter{Show: []string{"joetastic"}}, RatingMin: &seven}, "High"},
		"artist plus category": {lobby.PoolFilter{Artists: lobby.NameFilter{Show: []string{"camellia"}}, Categories: []string{"standard_acc"}}, "Mid"},
	}
	for name, tc := range cases {
		got := strings.Join(titlesDrawn(t, picker, []lobby.PoolPick{{ID: poolID, Filter: tc.filter}}), ",")
		if got != tc.want {
			t.Errorf("%s: drew %q, want %q", name, got, tc.want)
		}
	}
}

func TestCountReportsMatchesPerPool(t *testing.T) {
	_, picker, poolID := filteredPool(t)
	seven := 7.0
	counts, err := picker.Count(context.Background(), []lobby.PoolPick{{ID: poolID, Filter: lobby.PoolFilter{RatingMin: &seven}}})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if counts[poolID] != 1 {
		t.Errorf("counted %d songs at 7 and up, want 1", counts[poolID])
	}
	counts, err = picker.Count(context.Background(), []lobby.PoolPick{{ID: poolID}})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if counts[poolID] != 3 {
		t.Errorf("counted %d unfiltered songs, want 3", counts[poolID])
	}
	empty, err := picker.Count(context.Background(), nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("counting nothing = %v, %v", empty, err)
	}
}

func TestASongPassesIfAnySelectedPoolAllowsIt(t *testing.T) {
	pool, picker, accPool := filteredPool(t)
	catalogue := filteredCatalogue()
	if _, err := syncerFor(t, pool, &fakeSource{kind: "scoresaber", maps: &catalogue, pageSize: 100}).Reconcile(context.Background()); err != nil {
		t.Fatalf("scoresaber reconcile: %v", err)
	}
	var ssPool string
	if err := pool.QueryRow(context.Background(), `SELECT id FROM pool WHERE slug = 'scoresaber-ranked'`).Scan(&ssPool); err != nil {
		t.Fatal(err)
	}
	nine := 9.0
	picks := []lobby.PoolPick{
		{ID: accPool, Filter: lobby.PoolFilter{RatingMin: &nine}},
		{ID: ssPool, Filter: lobby.PoolFilter{Mappers: lobby.NameFilter{Show: []string{"aquaflee"}}}},
	}
	if got := strings.Join(titlesDrawn(t, picker, picks), ","); got != "High,Low,Mid" {
		t.Errorf("drew %q, want every song at least one pool's filter lets through, each once", got)
	}
}

func TestPoolsReportRatingSpreadAndCategories(t *testing.T) {
	pool, _, _ := filteredPool(t)
	var rating string
	var low, high float64
	var categories []string
	err := pool.QueryRow(context.Background(), `
		SELECT coalesce(src.rating_kind, 'stars'), min(sd.rating), max(sd.rating),
		       array_remove(array_agg(DISTINCT sd.category ORDER BY sd.category), '')
		FROM pool p
		JOIN source src ON src.id = p.source_id
		JOIN pool_song ps ON ps.pool_id = p.id
		JOIN song_difficulty sd ON sd.song_id = ps.song_id AND sd.source_id = p.source_id
		WHERE p.slug = 'accsaber-ranked' GROUP BY src.rating_kind`).Scan(&rating, &low, &high, &categories)
	if err != nil {
		t.Fatal(err)
	}
	if rating != "complexity" || low != 3.2 || high != 9.8 {
		t.Errorf("rating %s spread %v to %v, want complexity 3.2 to 9.8 from the stored difficulties", rating, low, high)
	}
	if strings.Join(categories, ",") != "standard_acc,tech_acc,true_acc" {
		t.Errorf("categories = %v", categories)
	}
}

func suggestionCatalogue() []RankedMap {
	anthem := testMap(1)
	anthem.Title = "Nekomata Anthem"
	anthem.Artist = "Someone Else"
	zebra := testMap(2)
	zebra.Title = "Zebra"
	zebra.Artist = "Nekomata"
	fine := testMap(3)
	fine.Title = "I'll Be Fine"
	fine.Artist = "Rameses B"
	line := testMap(4)
	line.Title = "Fine Line"
	line.Artist = "Nekomata"
	return []RankedMap{anthem, zebra, fine, line}
}

func suggested(t *testing.T, picker *Picker, picks []lobby.PoolPick, query string, limit int) string {
	t.Helper()
	found, err := picker.Suggest(context.Background(), picks, query, limit)
	if err != nil {
		t.Fatalf("suggest %q: %v", query, err)
	}
	labels := make([]string, 0, len(found))
	for _, suggestion := range found {
		labels = append(labels, suggestion.Title+" by "+suggestion.Artist)
	}
	return strings.Join(labels, ",")
}

func TestSuggestionsRankTitlesBeforeArtistsThenByPosition(t *testing.T) {
	_, picker, poolID := syncedPool(t, suggestionCatalogue())
	picks := []lobby.PoolPick{{ID: poolID}}

	if got := suggested(t, picker, picks, "nekomata", 10); got != "Nekomata Anthem by Someone Else,Fine Line by Nekomata,Zebra by Nekomata" {
		t.Errorf("suggestions = %q, want the title match first and the artist matches sorted by title", got)
	}
	if got := suggested(t, picker, picks, "fine", 10); got != "Fine Line by Nekomata,I'll Be Fine by Rameses B" {
		t.Errorf("suggestions = %q, want the earlier match first", got)
	}
	if got := suggested(t, picker, picks, "nekomata", 2); got != "Nekomata Anthem by Someone Else,Fine Line by Nekomata" {
		t.Errorf("suggestions = %q, want the limit honoured", got)
	}
	if got := suggested(t, picker, picks, "zzzz", 10); got != "" {
		t.Errorf("suggestions = %q, want nothing", got)
	}
}

func TestSuggestionsStayInsideThePickedPoolsAndFilters(t *testing.T) {
	pool, picker, accPool := filteredPool(t)
	ghost := testMap(9)
	ghost.Title = "Ghost"
	ghost.Artist = "Camellia"
	elsewhere := []RankedMap{ghost}
	if _, err := syncerFor(t, pool, &fakeSource{kind: "scoresaber", maps: &elsewhere, pageSize: 100}).Reconcile(context.Background()); err != nil {
		t.Fatalf("scoresaber reconcile: %v", err)
	}
	four := 4.0

	if got := suggested(t, picker, []lobby.PoolPick{{ID: accPool}}, "camellia", 10); got != "Low by Camellia,Mid by Camellia" {
		t.Errorf("suggestions = %q, want only the picked pool's songs", got)
	}
	if got := suggested(t, picker, []lobby.PoolPick{{ID: accPool, Filter: lobby.PoolFilter{RatingMax: &four}}}, "camellia", 10); got != "Low by Camellia" {
		t.Errorf("suggestions = %q, want the pool filter applied", got)
	}
}
