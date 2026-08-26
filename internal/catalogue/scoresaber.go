package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	scoreSaberKind     = "scoresaber"
	scoreSaberBaseURL  = "https://scoresaber.com/api/v2"
	scoreSaberPageSize = 100
	rankedStatus       = "RANKED"
	sortByLatestRanked = "latestRankedAt"
)

type ScoreSaberMap struct {
	ID              json.Number             `json:"id"`
	Hash            string                  `json:"hash"`
	BeatSaverID     string                  `json:"bsid"`
	SongName        string                  `json:"songName"`
	SongSubName     string                  `json:"songSubName"`
	SongAuthorName  string                  `json:"songAuthorName"`
	LevelAuthorName string                  `json:"levelAuthorName"`
	BPM             float64                 `json:"bpm"`
	CoverURL        string                  `json:"coverUrl"`
	Leaderboards    []scoreSaberLeaderboard `json:"leaderboards"`
}

type scoreSaberLeaderboard struct {
	Difficulty    int             `json:"difficulty"`
	RawDifficulty string          `json:"rawDifficulty"`
	Realm         scoreSaberRealm `json:"realm"`
}

type scoreSaberRealm struct {
	LeaderboardStatus string     `json:"leaderboardStatus"`
	Stars             float64    `json:"stars"`
	RankedAt          *time.Time `json:"rankedAt"`
}

type scoreSaberPage struct {
	Data     []ScoreSaberMap    `json:"data"`
	Metadata scoreSaberMetadata `json:"metadata"`
}

type scoreSaberMetadata struct {
	Page       int `json:"page"`
	TotalItems int `json:"totalItems"`
	TotalPages int `json:"totalPages"`
}

func (m ScoreSaberMap) ExternalID() string {
	return m.ID.String()
}

func (m ScoreSaberMap) rankedDifficulties() []Difficulty {
	var found []Difficulty
	for _, board := range m.Leaderboards {
		if board.Realm.LeaderboardStatus != rankedStatus {
			continue
		}
		order, name := scoreSaberDifficulty(board)
		found = append(found, Difficulty{Order: order, Name: name, Rating: board.Realm.Stars, RankedAt: board.Realm.RankedAt})
	}
	return sortedByOrder(found)
}

func (m ScoreSaberMap) ranked() (RankedMap, bool) {
	difficulties := m.rankedDifficulties()
	if len(difficulties) == 0 {
		return RankedMap{}, false
	}
	return RankedMap{
		Hash:         m.Hash,
		ExternalID:   m.ExternalID(),
		BeatSaverID:  m.BeatSaverID,
		Title:        m.SongName,
		Subtitle:     m.SongSubName,
		Artist:       m.SongAuthorName,
		Mapper:       m.LevelAuthorName,
		BPM:          m.BPM,
		CoverURL:     m.CoverURL,
		Difficulties: difficulties,
	}, true
}

func scoreSaberDifficulty(board scoreSaberLeaderboard) (int, string) {
	trimmed := strings.TrimPrefix(board.RawDifficulty, "_")
	if raw, _, found := strings.Cut(trimmed, "_"); found && raw != "" {
		return difficultyByName(raw)
	}
	return difficultyByOrder(board.Difficulty)
}

func rankedMaps(page []ScoreSaberMap) []RankedMap {
	ranked := make([]RankedMap, 0, len(page))
	for _, m := range page {
		if converted, ok := m.ranked(); ok {
			ranked = append(ranked, converted)
		}
	}
	return ranked
}

type ScoreSaberClient struct {
	beatSaber
	client  *politeClient
	baseURL string
}

func NewScoreSaberClient(beatSaver *BeatSaverClient, userAgent string, minInterval time.Duration) *ScoreSaberClient {
	return &ScoreSaberClient{beatSaber: beatSaber{beatSaver}, client: newPoliteClient(userAgent, minInterval), baseURL: scoreSaberBaseURL}
}

func (c *ScoreSaberClient) Kind() string { return scoreSaberKind }

func (c *ScoreSaberClient) Pool() PoolSpec {
	return PoolSpec{Slug: "scoresaber-ranked", Name: "ScoreSaber Ranked", Blurb: "Every map currently ranked on ScoreSaber."}
}

func (c *ScoreSaberClient) rankedPage(ctx context.Context, page int, newestFirst bool) (scoreSaberPage, error) {
	query := url.Values{}
	query.Set("status", rankedStatus)
	query.Set("page", strconv.Itoa(page))
	query.Set("limit", strconv.Itoa(scoreSaberPageSize))
	if newestFirst {
		query.Set("sortBy", sortByLatestRanked)
		query.Set("sortDirection", "desc")
	}
	body, err := c.client.get(ctx, c.baseURL+"/maps?"+query.Encode())
	if err != nil {
		return scoreSaberPage{}, err
	}
	return decode[scoreSaberPage](body)
}

func (c *ScoreSaberClient) Rating(ctx context.Context, ref MapRef) ([]Difficulty, error) {
	if ref.ExternalID == "" {
		return nil, fmt.Errorf("scoresaber map %s has no id", ref.Hash)
	}
	body, err := c.client.get(ctx, c.baseURL+"/maps/"+url.PathEscape(ref.ExternalID))
	if err != nil {
		return nil, fmt.Errorf("scoresaber map %s: %w", ref.ExternalID, err)
	}
	found, err := decode[ScoreSaberMap](body)
	if err != nil {
		return nil, err
	}
	return found.rankedDifficulties(), nil
}

func (c *ScoreSaberClient) EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	for page := 1; ; page++ {
		result, err := c.rankedPage(ctx, page, newestFirst)
		if err != nil {
			return fmt.Errorf("scoresaber page %d: %w", page, err)
		}
		keepGoing, err := visit(rankedMaps(result.Data))
		if err != nil {
			return err
		}
		if !keepGoing || page >= result.Metadata.TotalPages || len(result.Data) == 0 {
			return nil
		}
	}
}
