package catalogue

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	accSaberKind    = "accsaber"
	accSaberBaseURL = "https://api.accsaber.com/v1"
	accSaberRanked  = "RANKED"
)

type accSaberRankedDifficulty struct {
	SongHash     string     `json:"songHash"`
	SongName     string     `json:"songName"`
	Difficulty   string     `json:"difficulty"`
	Complexity   *float64   `json:"complexity"`
	CategoryCode string     `json:"categoryCode"`
	RankedAt     *time.Time `json:"rankedAt"`
}

type accSaberMap struct {
	SongHash     string               `json:"songHash"`
	Difficulties []accSaberDifficulty `json:"difficulties"`
}

type accSaberDifficulty struct {
	Difficulty string     `json:"difficulty"`
	Status     string     `json:"status"`
	Complexity *float64   `json:"complexity"`
	CategoryID string     `json:"categoryId"`
	RankedAt   *time.Time `json:"rankedAt"`
}

func (d accSaberRankedDifficulty) difficulty() Difficulty {
	order, name := difficultyByName(d.Difficulty)
	return Difficulty{Order: order, Name: name, Category: d.CategoryCode, Rating: rating(d.Complexity), RankedAt: d.RankedAt}
}

func (m accSaberMap) rankedDifficulties() []Difficulty {
	var found []Difficulty
	for _, entry := range m.Difficulties {
		if entry.Status != accSaberRanked {
			continue
		}
		order, name := difficultyByName(entry.Difficulty)
		found = append(found, Difficulty{Order: order, Name: name, Category: entry.CategoryID, Rating: rating(entry.Complexity), RankedAt: entry.RankedAt})
	}
	return sortedByOrder(found)
}

func rating(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

func groupByHash(entries []accSaberRankedDifficulty) []RankedMap {
	byHash := make(map[string]*RankedMap)
	var order []string
	for _, entry := range entries {
		hash := strings.ToLower(entry.SongHash)
		if hash == "" {
			continue
		}
		found, ok := byHash[hash]
		if !ok {
			found = &RankedMap{Hash: hash, ExternalID: hash, Title: entry.SongName}
			byHash[hash] = found
			order = append(order, hash)
		}
		found.Difficulties = append(found.Difficulties, entry.difficulty())
	}
	maps := make([]RankedMap, 0, len(order))
	for _, hash := range order {
		found := byHash[hash]
		found.Difficulties = sortedByOrder(found.Difficulties)
		maps = append(maps, *found)
	}
	return maps
}

func newestFirstOrder(maps []RankedMap) []RankedMap {
	slices.SortStableFunc(maps, func(a, b RankedMap) int {
		return rankedMoment(b).Compare(rankedMoment(a))
	})
	return maps
}

func rankedMoment(m RankedMap) time.Time {
	if at := m.RankedAt(); at != nil {
		return *at
	}
	return time.Time{}
}

type AccSaberClient struct {
	beatSaber
	client  *politeClient
	baseURL string
}

func NewAccSaberClient(beatSaver *BeatSaverClient, userAgent string, minInterval time.Duration) *AccSaberClient {
	return &AccSaberClient{beatSaber: beatSaber{beatSaver}, client: newPoliteClient(userAgent, minInterval), baseURL: accSaberBaseURL}
}

func (c *AccSaberClient) Kind() string { return accSaberKind }

func (c *AccSaberClient) Pool() PoolSpec {
	return PoolSpec{Slug: "accsaber-ranked", Name: "AccSaber Ranked", Blurb: "Every map currently ranked on AccSaber."}
}

func (c *AccSaberClient) EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	body, err := c.client.get(ctx, c.baseURL+"/maps/difficulties/all")
	if err != nil {
		return fmt.Errorf("accsaber ranked difficulties: %w", err)
	}
	entries, err := decode[[]accSaberRankedDifficulty](body)
	if err != nil {
		return err
	}
	maps := groupByHash(entries)
	if newestFirst {
		maps = newestFirstOrder(maps)
	}
	_, err = visit(maps)
	return err
}

func (c *AccSaberClient) Rating(ctx context.Context, ref MapRef) ([]Difficulty, error) {
	body, err := c.client.get(ctx, c.baseURL+"/maps/hash/"+url.PathEscape(strings.ToLower(ref.Hash)))
	if err != nil {
		return nil, fmt.Errorf("accsaber map %s: %w", ref.Hash, err)
	}
	found, err := decode[accSaberMap](body)
	if err != nil {
		return nil, err
	}
	return found.rankedDifficulties(), nil
}
