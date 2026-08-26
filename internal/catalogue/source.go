package catalogue

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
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
	Difficulties []Difficulty
}

type MapRef struct {
	Hash       string
	ExternalID string
}

type RankedSource interface {
	Kind() string
	Pool() PoolSpec
	EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error
	Rating(ctx context.Context, ref MapRef) ([]Difficulty, error)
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

var difficultyOrders = map[string]int{"easy": 1, "normal": 3, "hard": 5, "expert": 7, "expertplus": 9}

var difficultyNames = map[int]string{1: "Easy", 3: "Normal", 5: "Hard", 7: "Expert", 9: "Expert+"}

func difficultyByName(raw string) (int, string) {
	key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(raw, "_", ""), "+", "plus"))
	order, ok := difficultyOrders[key]
	if !ok {
		return 0, "Unknown"
	}
	return order, difficultyNames[order]
}

func difficultyByOrder(order int) (int, string) {
	name, ok := difficultyNames[order]
	if !ok {
		return 0, "Unknown"
	}
	return order, name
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
