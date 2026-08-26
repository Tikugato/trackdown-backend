package catalogue

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/audio"
)

var earliestPlausibleRank = time.Date(2018, time.January, 1, 0, 0, 0, 0, time.UTC)

const (
	RatingStars      = "stars"
	RatingComplexity = "complexity"
	rankedKind       = "ranked"
)

type PoolSpec struct {
	Slug  string
	Name  string
	Blurb string
}

type Difficulty struct {
	Order    int
	Name     string
	Category string
	Rating   float64
	RankedAt *time.Time
}

type RankedMap struct {
	Hash         string
	ExternalID   string
	BeatSaverID  string
	Title        string
	Subtitle     string
	Artist       string
	Mapper       string
	BPM          float64
	Duration     time.Duration
	CoverURL     string
	AlsoKnownAs  []string
	Difficulties []Difficulty
}

type MapRef struct {
	Hash        string
	ExternalID  string
	BeatSaverID string
}

type RankedSource interface {
	Kind() string
	Pool() PoolSpec
	EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error
	Rating(ctx context.Context, ref MapRef) ([]Difficulty, error)
	Complete(ctx context.Context, found []RankedMap) ([]RankedMap, error)
	Audio() audio.Resolver
	Link(ref MapRef) (string, string)
}

func Kinds(sources []RankedSource) []string {
	kinds := make([]string, 0, len(sources))
	for _, source := range sources {
		kinds = append(kinds, source.Kind())
	}
	return kinds
}

func Upstreams(sources []RankedSource) map[string]audio.Resolver {
	upstreams := make(map[string]audio.Resolver, len(sources))
	for _, source := range sources {
		upstreams[source.Kind()] = source.Audio()
	}
	return upstreams
}

func (m RankedMap) RankedAt() *time.Time {
	var earliest *time.Time
	for _, difficulty := range m.Difficulties {
		moment := difficulty.RankedAt
		if moment == nil || moment.Before(earliestPlausibleRank) {
			continue
		}
		if earliest == nil || moment.Before(*earliest) {
			earliest = moment
		}
	}
	return earliest
}

func sortedByOrder(difficulties []Difficulty) []Difficulty {
	slices.SortStableFunc(difficulties, func(a, b Difficulty) int { return a.Order - b.Order })
	return difficulties
}

func ratingLabel(difficulties []Difficulty) string {
	parts := make([]string, 0, len(difficulties))
	for _, entry := range sortedByOrder(difficulties) {
		if entry.Rating <= 0 {
			continue
		}
		parts = append(parts, entry.Name+": "+strconv.FormatFloat(entry.Rating, 'f', 2, 64))
	}
	return strings.Join(parts, ", ")
}

func unixTime(seconds int64) *time.Time {
	if seconds <= 0 {
		return nil
	}
	moment := time.Unix(seconds, 0).UTC()
	return &moment
}
