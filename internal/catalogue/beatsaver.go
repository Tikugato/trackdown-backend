package catalogue

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	beatSaverBaseURL   = "https://api.beatsaver.com"
	beatSaverBatchSize = 50
)

type BeatSaverMap struct {
	ID       string             `json:"id"`
	Metadata BeatSaverDetails   `json:"metadata"`
	Versions []BeatSaverVersion `json:"versions"`
}

type BeatSaverVersion struct {
	Hash        string `json:"hash"`
	DownloadURL string `json:"downloadURL"`
	CoverURL    string `json:"coverURL"`
}

type BeatSaverDetails struct {
	Duration        int     `json:"duration"`
	BPM             float64 `json:"bpm"`
	SongName        string  `json:"songName"`
	SongSubName     string  `json:"songSubName"`
	SongAuthorName  string  `json:"songAuthorName"`
	LevelAuthorName string  `json:"levelAuthorName"`
}

type BeatSaverClient struct {
	client   *politeClient
	baseURL  string
	inFlight sync.Mutex
}

func NewBeatSaverClient(userAgent string, minInterval time.Duration) *BeatSaverClient {
	return &BeatSaverClient{client: newPoliteClient(userAgent, minInterval), baseURL: beatSaverBaseURL}
}

func (c *BeatSaverClient) MapsByHash(ctx context.Context, hashes []string) (map[string]BeatSaverMap, error) {
	resolved := make(map[string]BeatSaverMap, len(hashes))
	for chunk := range slices.Chunk(lowercased(hashes), beatSaverBatchSize) {
		batch, err := c.batch(ctx, chunk)
		if err != nil {
			return nil, err
		}
		maps.Copy(resolved, batch)
	}
	return resolved, nil
}

func (c *BeatSaverClient) batch(ctx context.Context, hashes []string) (map[string]BeatSaverMap, error) {
	c.inFlight.Lock()
	defer c.inFlight.Unlock()

	body, err := c.client.get(ctx, c.baseURL+"/maps/hash/"+strings.Join(hashes, ","))
	if err != nil {
		return nil, fmt.Errorf("beatsaver batch of %d: %w", len(hashes), err)
	}
	if len(hashes) == 1 {
		single, err := decode[BeatSaverMap](body)
		if err != nil {
			return nil, err
		}
		return keyed(hashes[0], single), nil
	}
	batch, err := decode[map[string]BeatSaverMap](body)
	if err != nil {
		return nil, err
	}
	return withoutMisses(batch), nil
}

func keyed(hash string, found BeatSaverMap) map[string]BeatSaverMap {
	if found.ID == "" {
		return nil
	}
	return map[string]BeatSaverMap{hash: found}
}

func withoutMisses(batch map[string]BeatSaverMap) map[string]BeatSaverMap {
	for hash, found := range batch {
		if found.ID == "" {
			delete(batch, hash)
		}
	}
	return batch
}

func lowercased(values []string) []string {
	lowered := make([]string, len(values))
	for i, value := range values {
		lowered[i] = strings.ToLower(value)
	}
	return lowered
}

func (c *BeatSaverClient) DownloadURL(ctx context.Context, hash string) (string, error) {
	resolved, err := c.MapsByHash(ctx, []string{hash})
	if err != nil {
		return "", err
	}
	found, ok := resolved[strings.ToLower(hash)]
	if !ok {
		return "", fmt.Errorf("beatsaver does not know hash %s", strings.ToLower(hash))
	}
	url := found.versionFor(hash).DownloadURL
	if url == "" {
		return "", fmt.Errorf("beatsaver has no download url for hash %s", strings.ToLower(hash))
	}
	return url, nil
}

func (c *BeatSaverClient) Retained() bool { return true }

func (m BeatSaverMap) versionFor(hash string) BeatSaverVersion {
	for _, version := range m.Versions {
		if strings.EqualFold(version.Hash, hash) {
			return version
		}
	}
	if len(m.Versions) > 0 {
		return m.Versions[0]
	}
	return BeatSaverVersion{}
}
