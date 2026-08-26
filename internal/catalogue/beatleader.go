package catalogue

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

const (
	beatLeaderKind         = "beatleader"
	beatLeaderBaseURL      = "https://api.beatleader.com"
	beatLeaderPageSize     = 500
	beatLeaderRankedStatus = 3
)

type beatLeaderMap struct {
	ID           string                 `json:"id"`
	Hash         string                 `json:"hash"`
	Name         string                 `json:"name"`
	SubName      string                 `json:"subName"`
	Author       string                 `json:"author"`
	Mapper       string                 `json:"mapper"`
	CoverImage   string                 `json:"coverImage"`
	BPM          float64                `json:"bpm"`
	Duration     int                    `json:"duration"`
	Difficulties []beatLeaderDifficulty `json:"difficulties"`
}

type beatLeaderDifficulty struct {
	DifficultyName string   `json:"difficultyName"`
	ModeName       string   `json:"modeName"`
	Status         int      `json:"status"`
	Stars          *float64 `json:"stars"`
	RankedTime     int64    `json:"rankedTime"`
}

type beatLeaderPage struct {
	Data     []beatLeaderMap    `json:"data"`
	Metadata beatLeaderMetadata `json:"metadata"`
}

type beatLeaderMetadata struct {
	ItemsPerPage int `json:"itemsPerPage"`
	Page         int `json:"page"`
	Total        int `json:"total"`
}

func (m beatLeaderMap) rankedDifficulties() []Difficulty {
	var found []Difficulty
	for _, entry := range m.Difficulties {
		if entry.Status != beatLeaderRankedStatus || entry.Stars == nil {
			continue
		}
		order, name := difficultyByName(entry.DifficultyName)
		found = append(found, Difficulty{
			Order:    order,
			Name:     name,
			Category: entry.ModeName,
			Rating:   *entry.Stars,
			RankedAt: unixTime(entry.RankedTime),
		})
	}
	return sortedByOrder(found)
}

func (m beatLeaderMap) ranked() (RankedMap, bool) {
	difficulties := m.rankedDifficulties()
	if len(difficulties) == 0 || m.Hash == "" {
		return RankedMap{}, false
	}
	return RankedMap{
		Hash:         m.Hash,
		ExternalID:   m.ID,
		Title:        m.Name,
		Subtitle:     m.SubName,
		Artist:       m.Author,
		Mapper:       m.Mapper,
		BPM:          m.BPM,
		Duration:     time.Duration(m.Duration) * time.Second,
		CoverURL:     m.CoverImage,
		Difficulties: difficulties,
	}, true
}

type BeatLeaderClient struct {
	beatSaber
	client  *politeClient
	baseURL string
}

func NewBeatLeaderClient(beatSaver *BeatSaverClient, userAgent string, minInterval time.Duration) *BeatLeaderClient {
	return &BeatLeaderClient{beatSaber: beatSaber{beatSaver}, client: newPoliteClient(userAgent, minInterval), baseURL: beatLeaderBaseURL}
}

func (c *BeatLeaderClient) Kind() string { return beatLeaderKind }

func (c *BeatLeaderClient) Pool() PoolSpec {
	return PoolSpec{Slug: "beatleader-ranked", Name: "BeatLeader Ranked", Blurb: "Every map currently ranked on BeatLeader."}
}

func (c *BeatLeaderClient) rankedPage(ctx context.Context, page int) (beatLeaderPage, error) {
	query := url.Values{}
	query.Set("type", "ranked")
	query.Set("page", strconv.Itoa(page))
	query.Set("count", strconv.Itoa(beatLeaderPageSize))
	query.Set("sortBy", "timestamp")
	query.Set("order", "desc")
	body, err := c.client.get(ctx, c.baseURL+"/maps?"+query.Encode())
	if err != nil {
		return beatLeaderPage{}, err
	}
	return decode[beatLeaderPage](body)
}

func (c *BeatLeaderClient) EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	for page := 1; ; page++ {
		result, err := c.rankedPage(ctx, page)
		if err != nil {
			return fmt.Errorf("beatleader page %d: %w", page, err)
		}
		ranked := make([]RankedMap, 0, len(result.Data))
		for _, m := range result.Data {
			if converted, ok := m.ranked(); ok {
				ranked = append(ranked, converted)
			}
		}
		keepGoing, err := visit(ranked)
		if err != nil {
			return err
		}
		if !keepGoing || len(result.Data) == 0 || page*beatLeaderPageSize >= result.Metadata.Total {
			return nil
		}
	}
}

func (c *BeatLeaderClient) Rating(ctx context.Context, ref MapRef) ([]Difficulty, error) {
	body, err := c.client.get(ctx, c.baseURL+"/map/hash/"+url.PathEscape(ref.Hash))
	if err != nil {
		return nil, fmt.Errorf("beatleader map %s: %w", ref.Hash, err)
	}
	found, err := decode[beatLeaderMap](body)
	if err != nil {
		return nil, err
	}
	return found.rankedDifficulties(), nil
}
