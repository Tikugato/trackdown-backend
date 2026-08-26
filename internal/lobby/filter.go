package lobby

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tikugato/trackdown-backend/internal/matching"
)

const (
	maxFilterTerms      = 20
	maxFilterTermRunes  = 60
	maxFilterCategories = 10
)

type NameFilter struct {
	Show    []string `json:"show,omitempty"`
	ShowAll bool     `json:"show_all,omitempty"`
	Hide    []string `json:"hide,omitempty"`
	HideAll bool     `json:"hide_all,omitempty"`
}

type PoolFilter struct {
	RatingMin  *float64   `json:"rating_min,omitempty"`
	RatingMax  *float64   `json:"rating_max,omitempty"`
	RankedFrom string     `json:"ranked_from,omitempty"`
	RankedTo   string     `json:"ranked_to,omitempty"`
	Categories []string   `json:"categories,omitempty"`
	Mappers    NameFilter `json:"mappers"`
	Artists    NameFilter `json:"artists"`
}

type PoolPick struct {
	ID     string
	Filter PoolFilter
}

func (n NameFilter) normalized() NameFilter {
	n.Show = cleanTerms(n.Show, matching.Normalize)
	n.Hide = cleanTerms(n.Hide, matching.Normalize)
	n.ShowAll = n.ShowAll && len(n.Show) > 1
	n.HideAll = n.HideAll && len(n.Hide) > 1
	return n
}

func (n NameFilter) empty() bool {
	return len(n.Show) == 0 && len(n.Hide) == 0
}

func (n NameFilter) validate(label string) []string {
	var problems []string
	for _, list := range [][]string{n.Show, n.Hide} {
		if len(list) > maxFilterTerms {
			problems = append(problems, fmt.Sprintf("%s lists take at most %d names", label, maxFilterTerms))
		}
		for _, term := range list {
			if utf8.RuneCountInString(term) > maxFilterTermRunes {
				problems = append(problems, fmt.Sprintf("%s names are at most %d characters", label, maxFilterTermRunes))
				break
			}
		}
	}
	return problems
}

func (f PoolFilter) normalized() PoolFilter {
	f.Categories = cleanTerms(f.Categories, strings.ToLower)
	f.Mappers = f.Mappers.normalized()
	f.Artists = f.Artists.normalized()
	return f
}

func (f PoolFilter) Empty() bool {
	return f.RatingMin == nil && f.RatingMax == nil && f.RankedFrom == "" && f.RankedTo == "" &&
		len(f.Categories) == 0 && f.Mappers.empty() && f.Artists.empty()
}

func (f PoolFilter) validate() []string {
	var problems []string
	if (f.RatingMin != nil && *f.RatingMin < 0) || (f.RatingMax != nil && *f.RatingMax < 0) {
		problems = append(problems, "rating bounds cannot be negative")
	}
	if f.RatingMin != nil && f.RatingMax != nil && *f.RatingMin > *f.RatingMax {
		problems = append(problems, "rating_min cannot exceed rating_max")
	}
	from, fromErr := parseDay(f.RankedFrom)
	to, toErr := parseDay(f.RankedTo)
	if fromErr != nil || toErr != nil {
		problems = append(problems, "ranked dates must look like 2024-05-01")
	} else if f.RankedFrom != "" && f.RankedTo != "" && from.After(to) {
		problems = append(problems, "ranked_from cannot be after ranked_to")
	}
	if len(f.Categories) > maxFilterCategories {
		problems = append(problems, fmt.Sprintf("at most %d categories", maxFilterCategories))
	}
	problems = append(problems, f.Mappers.validate("mapper")...)
	problems = append(problems, f.Artists.validate("artist")...)
	return problems
}

func parseDay(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.DateOnly, value)
}

func cleanTerms(terms []string, clean func(string) string) []string {
	kept := make([]string, 0, len(terms))
	for _, term := range terms {
		if cleaned := strings.TrimSpace(clean(term)); cleaned != "" {
			kept = append(kept, cleaned)
		}
	}
	kept = slices.Compact(slices.Sorted(slices.Values(kept)))
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func normalizedFilters(filters map[string]PoolFilter, poolIDs []string) map[string]PoolFilter {
	kept := make(map[string]PoolFilter)
	for _, id := range poolIDs {
		filter, ok := filters[id]
		if !ok {
			continue
		}
		if filter = filter.normalized(); !filter.Empty() {
			kept[id] = filter
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func NormalizedFilters(filters map[string]PoolFilter) map[string]PoolFilter {
	return normalizedFilters(filters, slices.Sorted(maps.Keys(filters)))
}

func (s Settings) Picks() []PoolPick {
	picks := make([]PoolPick, 0, len(s.PoolIDs))
	for _, id := range s.PoolIDs {
		picks = append(picks, PoolPick{ID: id, Filter: s.Filters[id]})
	}
	return picks
}

func PicksFor(poolIDs []string, filters map[string]PoolFilter) ([]PoolPick, error) {
	chosen := Settings{PoolIDs: poolIDs, Filters: filters}.Normalized()
	var problems []string
	for _, filter := range chosen.Filters {
		problems = append(problems, filter.validate()...)
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("invalid filters: %s", strings.Join(problems, "; "))
	}
	return chosen.Picks(), nil
}
