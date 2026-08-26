package catalogue

import (
	"context"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/audio"
)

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

type beatSaber struct {
	beatSaver *BeatSaverClient
}

func (b beatSaber) Complete(ctx context.Context, found []RankedMap) ([]RankedMap, error) {
	resolved, err := b.beatSaver.MapsByHash(ctx, hashesOf(found))
	if err != nil {
		return nil, err
	}
	complete := make([]RankedMap, 0, len(found))
	for _, m := range found {
		details, ok := resolved[strings.ToLower(m.Hash)]
		if !ok {
			continue
		}
		complete = append(complete, m.withBeatSaver(details))
	}
	return complete, nil
}

func (b beatSaber) Audio() audio.Resolver {
	return b.beatSaver
}

func (b beatSaber) Link(ref MapRef) (string, string) {
	if ref.BeatSaverID == "" {
		return "", ""
	}
	return "BeatSaver", "https://beatsaver.com/maps/" + ref.BeatSaverID
}

func (m RankedMap) withBeatSaver(details BeatSaverMap) RankedMap {
	m.Duration = firstPositive(time.Duration(details.Metadata.Duration)*time.Second, m.Duration)
	m.Title = firstNonEmpty(m.Title, details.Metadata.SongName)
	m.Subtitle = firstNonEmpty(m.Subtitle, details.Metadata.SongSubName)
	m.Artist = firstNonEmpty(m.Artist, details.Metadata.SongAuthorName)
	m.Mapper = firstNonEmpty(m.Mapper, details.Metadata.LevelAuthorName)
	m.BeatSaverID = firstNonEmpty(m.BeatSaverID, details.ID)
	m.BPM = firstPositive(m.BPM, details.Metadata.BPM)
	m.CoverURL = firstNonEmpty(m.CoverURL, details.versionFor(m.Hash).CoverURL)
	return m
}

func hashesOf(maps []RankedMap) []string {
	hashes := make([]string, 0, len(maps))
	for _, m := range maps {
		hashes = append(hashes, m.Hash)
	}
	return hashes
}

func firstPositive[T ~float64 | ~int64](values ...T) T {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
