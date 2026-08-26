package lobby

import (
	"strings"
	"testing"
)

func filteredSettings(filters map[string]PoolFilter) Settings {
	s := testConfig(Race, 5).Settings
	s.PoolIDs = []string{"pool", "other"}
	s.Filters = filters
	return s
}

func TestFiltersNormaliseNamesAndDropWhatIsEmpty(t *testing.T) {
	s := filteredSettings(map[string]PoolFilter{
		"pool": {
			Mappers:    NameFilter{Show: []string{" Aquaflee ", "AQUAFLEE", "", "Joetastic"}, ShowAll: true, Hide: []string{"x"}, HideAll: true},
			Categories: []string{"True_Acc", "true_acc", " "},
		},
		"other":   {Mappers: NameFilter{Show: []string{"   "}}},
		"unknown": {RankedFrom: "2024-01-01"},
	})
	got := s.Normalized()

	pool := got.Filters["pool"]
	if strings.Join(pool.Mappers.Show, ",") != "aquaflee,joetastic" || !pool.Mappers.ShowAll {
		t.Errorf("mappers show = %v all=%v, want the two names normalised, deduped and sorted with all kept", pool.Mappers.Show, pool.Mappers.ShowAll)
	}
	if pool.Mappers.HideAll {
		t.Error("hide_all with a single name means nothing and must be dropped")
	}
	if strings.Join(pool.Categories, ",") != "true_acc" {
		t.Errorf("categories = %v, want one lowercase true_acc", pool.Categories)
	}
	if _, kept := got.Filters["other"]; kept {
		t.Error("a filter that normalises to nothing must be dropped")
	}
	if _, kept := got.Filters["unknown"]; kept {
		t.Error("a filter for a pool that is not selected must be dropped")
	}
	if filteredSettings(nil).Normalized().Filters != nil {
		t.Error("no filters must normalise to nil so the hash stays stable")
	}
}

func TestFiltersAffectTheConfigHash(t *testing.T) {
	plain := filteredSettings(nil)
	low := 4.0
	high := 8.0
	ranged := filteredSettings(map[string]PoolFilter{"pool": {RatingMin: &low, RatingMax: &high}})
	if plain.Hash() == ranged.Hash() {
		t.Error("a rating filter must change the config hash, games with different pools of songs are not the same board")
	}
	again := filteredSettings(map[string]PoolFilter{"pool": {RatingMin: &low, RatingMax: &high}, "other": {}})
	if ranged.Hash() != again.Hash() {
		t.Error("an empty filter on another pool must not change the hash")
	}
}

func TestFiltersAreValidated(t *testing.T) {
	low := 9.0
	high := 4.0
	negative := -1.0
	cases := map[string]PoolFilter{
		"rating_min above rating_max": {RatingMin: &low, RatingMax: &high},
		"negative rating":             {RatingMin: &negative},
		"bad date":                    {RankedFrom: "May 2024"},
		"from after to":               {RankedFrom: "2025-01-01", RankedTo: "2024-01-01"},
		"too many names":              {Mappers: NameFilter{Show: manyNames(21)}},
		"name too long":               {Artists: NameFilter{Hide: []string{strings.Repeat("a", 61)}}},
		"too many categories":         {Categories: manyNames(11)},
	}
	for name, filter := range cases {
		if err := filteredSettings(map[string]PoolFilter{"pool": filter}).Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	fine := filteredSettings(map[string]PoolFilter{"pool": {RatingMin: &high, RatingMax: &low, RankedFrom: "2024-01-01", RankedTo: "2025-01-01", Categories: []string{"true_acc"}}})
	if err := fine.Validate(); err != nil {
		t.Errorf("a sane filter was rejected: %v", err)
	}
}

func TestPicksCarryEachPoolsFilter(t *testing.T) {
	low := 5.0
	s := filteredSettings(map[string]PoolFilter{"pool": {RatingMin: &low}}).Normalized()
	picks := s.Picks()
	if len(picks) != 2 || picks[0].ID != "other" || picks[1].ID != "pool" {
		t.Fatalf("picks = %+v, want one per pool in normalised order", picks)
	}
	if !picks[0].Filter.Empty() || picks[1].Filter.RatingMin == nil {
		t.Errorf("picks = %+v, want the filter attached to its own pool only", picks)
	}
}

func manyNames(count int) []string {
	names := make([]string, 0, count)
	for i := range count {
		names = append(names, "name"+string(rune('a'+i)))
	}
	return names
}
