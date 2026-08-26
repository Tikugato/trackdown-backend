package lobby

import (
	"context"
	"strings"
	"time"

	"github.com/tikugato/trackdown-backend/internal/matching"
)

type Hint struct {
	Kind  string
	Value string
}

type Objective interface {
	Judge(guess string) matching.Verdict
	Hints() []Hint
	Reveal() Reveal
	Mask() Mask
	WithHint(Hint) Objective
}

type HintSink func(songID string, hint Hint) error

type Preparer interface {
	Prepare(ctx context.Context, tracks []Track, attach HintSink)
}

type Reveal struct {
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	Artist     string `json:"artist,omitempty"`
	Mapper     string `json:"mapper,omitempty"`
	CoverURL   string `json:"cover_url,omitempty"`
	SourceName string `json:"source_name,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
}

type Mask struct {
	Title  int `json:"title"`
	Artist int `json:"artist,omitempty"`
}

func wordsIn(value string) int {
	return len(strings.Fields(value))
}

type Track struct {
	SongID     string
	PoolID     string
	Source     string
	Rating     string
	AudioHash  string
	ExternalID string
	Duration   time.Duration
	Objective  Objective
}

type Suggestion struct {
	Title  string `json:"title"`
	Artist string `json:"artist"`
}

type Picker interface {
	Pick(ctx context.Context, pools []PoolPick, count int, seed string) ([]Track, error)
	Count(ctx context.Context, pools []PoolPick) (map[string]int, error)
	Suggest(ctx context.Context, pools []PoolPick, query string, limit int) ([]Suggestion, error)
}

type TitleObjective struct {
	Title      string
	Subtitle   string
	Artist     string
	Mapper     string
	CoverURL   string
	SourceName string
	SourceURL  string
	Candidate  matching.Candidate
	Available  []Hint
}

func (o TitleObjective) Reveal() Reveal {
	return Reveal{
		Title:      o.Title,
		Subtitle:   o.Subtitle,
		Artist:     o.Artist,
		Mapper:     o.Mapper,
		CoverURL:   o.CoverURL,
		SourceName: o.SourceName,
		SourceURL:  o.SourceURL,
	}
}

func (o TitleObjective) Mask() Mask {
	return Mask{Title: wordsIn(o.Title), Artist: wordsIn(o.Artist)}
}

func (o TitleObjective) Judge(guess string) matching.Verdict {
	return matching.Evaluate(guess, o.Candidate)
}

func (o TitleObjective) Hints() []Hint {
	return o.Available
}

func (o TitleObjective) WithHint(extra Hint) Objective {
	for _, existing := range o.Available {
		if existing.Kind == extra.Kind {
			return o
		}
	}
	o.Available = append(append([]Hint(nil), o.Available...), extra)
	return o
}
