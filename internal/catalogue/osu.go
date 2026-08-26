package catalogue

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tikugato/trackdown-backend/internal/audio"
)

const (
	osuKind        = "osu"
	osuBaseURL     = "https://osu.ppy.sh/api/v2"
	osuTokenURL    = "https://osu.ppy.sh/oauth/token"
	osuSiteURL     = "https://osu.ppy.sh/beatmapsets/"
	osuDirectURL   = "https://osu.direct/api/d/"
	osuMinInterval = time.Second
	osuTokenSlack  = time.Minute
)

var osuStatuses = []string{"ranked", "loved"}

var osuCategories = map[string]string{"ranked": "ranked", "approved": "ranked", "loved": "loved"}

type osuBeatmapset struct {
	ID            int64             `json:"id"`
	Artist        string            `json:"artist"`
	ArtistUnicode string            `json:"artist_unicode"`
	Title         string            `json:"title"`
	TitleUnicode  string            `json:"title_unicode"`
	Creator       string            `json:"creator"`
	BPM           float64           `json:"bpm"`
	Covers        map[string]string `json:"covers"`
	RankedDate    *time.Time        `json:"ranked_date"`
	Beatmaps      []osuBeatmap      `json:"beatmaps"`
}

type osuBeatmap struct {
	Version          string  `json:"version"`
	Status           string  `json:"status"`
	DifficultyRating float64 `json:"difficulty_rating"`
	TotalLength      int64   `json:"total_length"`
}

type osuSearchPage struct {
	Beatmapsets  []osuBeatmapset `json:"beatmapsets"`
	CursorString string          `json:"cursor_string"`
}

type osuGrant struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (s osuBeatmapset) ExternalID() string {
	return strconv.FormatInt(s.ID, 10)
}

func (s osuBeatmapset) listed() []osuBeatmap {
	var kept []osuBeatmap
	for _, beatmap := range s.Beatmaps {
		if _, ok := osuCategories[beatmap.Status]; ok {
			kept = append(kept, beatmap)
		}
	}
	slices.SortStableFunc(kept, func(a, b osuBeatmap) int { return cmp.Compare(a.DifficultyRating, b.DifficultyRating) })
	return kept
}

func (s osuBeatmapset) difficulties() []Difficulty {
	listed := s.listed()
	found := make([]Difficulty, 0, len(listed))
	for i, beatmap := range listed {
		found = append(found, Difficulty{
			Order:    i + 1,
			Name:     beatmap.Version,
			Category: osuCategories[beatmap.Status],
			Rating:   beatmap.DifficultyRating,
			RankedAt: s.RankedDate,
		})
	}
	return found
}

func (s osuBeatmapset) ranked() (RankedMap, bool) {
	difficulties := s.difficulties()
	if len(difficulties) == 0 || s.ID == 0 {
		return RankedMap{}, false
	}
	return RankedMap{
		Hash:         s.ExternalID(),
		ExternalID:   s.ExternalID(),
		Title:        s.Title,
		Artist:       s.Artist,
		Mapper:       s.Creator,
		BPM:          s.BPM,
		Duration:     s.duration(),
		CoverURL:     firstNonEmpty(s.Covers["list@2x"], s.Covers["list"], s.Covers["cover"]),
		AlsoKnownAs:  s.unicodeTitle(),
		Difficulties: difficulties,
	}, true
}

func (s osuBeatmapset) duration() time.Duration {
	var longest int64
	for _, beatmap := range s.Beatmaps {
		longest = max(longest, beatmap.TotalLength)
	}
	return time.Duration(longest) * time.Second
}

func (s osuBeatmapset) unicodeTitle() []string {
	if s.TitleUnicode == "" || s.TitleUnicode == s.Title {
		return nil
	}
	return []string{s.TitleUnicode}
}

func osuRankedMaps(page []osuBeatmapset) []RankedMap {
	ranked := make([]RankedMap, 0, len(page))
	for _, set := range page {
		if converted, ok := set.ranked(); ok {
			ranked = append(ranked, converted)
		}
	}
	return ranked
}

type OsuClient struct {
	client  *politeClient
	baseURL string
	token   *osuToken
}

func NewOsuClient(clientID, clientSecret, userAgent string) *OsuClient {
	client := newPoliteClient(userAgent, osuMinInterval)
	token := &osuToken{http: client.http, url: osuTokenURL, userAgent: userAgent, clientID: clientID, clientSecret: clientSecret}
	client.prepare = token.attach
	return &OsuClient{client: client, baseURL: osuBaseURL, token: token}
}

func (c *OsuClient) Kind() string { return osuKind }

func (c *OsuClient) Pool() PoolSpec {
	return PoolSpec{Slug: "osu", Name: "osu!", Blurb: "Every ranked and loved beatmapset on osu!."}
}

func (c *OsuClient) Complete(_ context.Context, found []RankedMap) ([]RankedMap, error) {
	return found, nil
}

func (c *OsuClient) Audio() audio.Resolver {
	return osuDirect{}
}

func (c *OsuClient) Link(ref MapRef) (string, string) {
	if ref.ExternalID == "" {
		return "", ""
	}
	return "osu!", osuSiteURL + ref.ExternalID
}

func (c *OsuClient) searchPage(ctx context.Context, status string, newestFirst bool, cursor string) (osuSearchPage, error) {
	query := url.Values{}
	query.Set("s", status)
	query.Set("sort", "ranked_"+sortDirection(newestFirst))
	if cursor != "" {
		query.Set("cursor_string", cursor)
	}
	body, err := c.client.get(ctx, c.baseURL+"/beatmapsets/search?"+query.Encode())
	if err != nil {
		return osuSearchPage{}, err
	}
	return decode[osuSearchPage](body)
}

func (c *OsuClient) EachRanked(ctx context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	for _, status := range osuStatuses {
		if err := c.walk(ctx, status, newestFirst, visit); err != nil {
			return err
		}
	}
	return nil
}

func (c *OsuClient) walk(ctx context.Context, status string, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	cursor := ""
	for {
		page, err := c.searchPage(ctx, status, newestFirst, cursor)
		if err != nil {
			return fmt.Errorf("osu %s search: %w", status, err)
		}
		keepGoing, err := visit(osuRankedMaps(page.Beatmapsets))
		if err != nil {
			return err
		}
		if !keepGoing || page.CursorString == "" || len(page.Beatmapsets) == 0 {
			return nil
		}
		cursor = page.CursorString
	}
}

func (c *OsuClient) Rating(ctx context.Context, ref MapRef) ([]Difficulty, error) {
	if ref.ExternalID == "" {
		return nil, fmt.Errorf("osu beatmapset %s has no id", ref.Hash)
	}
	body, err := c.client.get(ctx, c.baseURL+"/beatmapsets/"+url.PathEscape(ref.ExternalID))
	if err != nil {
		return nil, fmt.Errorf("osu beatmapset %s: %w", ref.ExternalID, err)
	}
	found, err := decode[osuBeatmapset](body)
	if err != nil {
		return nil, err
	}
	return found.difficulties(), nil
}

func sortDirection(newestFirst bool) string {
	if newestFirst {
		return "desc"
	}
	return "asc"
}

type osuDirect struct{}

func (osuDirect) DownloadURL(_ context.Context, key string) (string, error) {
	return osuDirectURL + url.PathEscape(key) + "?noVideo=1", nil
}

func (osuDirect) Retained() bool { return false }

type osuToken struct {
	http         *http.Client
	url          string
	userAgent    string
	clientID     string
	clientSecret string

	mu      sync.Mutex
	value   string
	expires time.Time
}

func (t *osuToken) attach(ctx context.Context, req *http.Request) error {
	token, err := t.current(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

func (t *osuToken) current(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if time.Until(t.expires) > osuTokenSlack {
		return t.value, nil
	}
	granted, err := t.grant(ctx)
	if err != nil {
		return "", fmt.Errorf("osu token: %w", err)
	}
	t.value = granted.AccessToken
	t.expires = time.Now().Add(time.Duration(granted.ExpiresIn) * time.Second)
	return t.value, nil
}

func (t *osuToken) grant(ctx context.Context) (osuGrant, error) {
	form := url.Values{}
	form.Set("client_id", t.clientID)
	form.Set("client_secret", t.clientSecret)
	form.Set("grant_type", "client_credentials")
	form.Set("scope", "public")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(form.Encode()))
	if err != nil {
		return osuGrant{}, err
	}
	req.Header.Set("User-Agent", t.userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.http.Do(req)
	if err != nil {
		return osuGrant{}, err
	}
	defer resp.Body.Close()
	body, _, err := readResponse(resp, t.url)
	if err != nil {
		return osuGrant{}, err
	}
	granted, err := decode[osuGrant](body)
	if err == nil && granted.AccessToken == "" {
		return osuGrant{}, fmt.Errorf("no access token in the response")
	}
	return granted, err
}
