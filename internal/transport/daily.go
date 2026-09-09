package transport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/daily"
	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	TypeDaily       = "daily"
	TypeDailyGuess  = "daily_guess"
	TypeDailySkip   = "daily_skip"
	TypeDailyHint   = "daily_hint"
	EventDailyState = "daily_state"
)

var (
	errNoDaily    = errors.New("the daily is not available")
	errDailyGuest = errors.New("log in with Discord to play the daily")
)

type DailyPlayer interface {
	State(ctx context.Context, player lobby.Player, poolID string) (daily.View, error)
	Guess(ctx context.Context, player lobby.Player, poolID, text string) (daily.View, error)
	Skip(ctx context.Context, player lobby.Player, poolID string) (daily.View, error)
	Hint(ctx context.Context, player lobby.Player, poolID, kind string) (daily.View, error)
	MediaFor(ctx context.Context, challengeID, item, playerID string) (lobby.RoundMedia, error)
}

type DailyData struct {
	PoolID string `json:"pool"`
	Text   string `json:"text,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

type DailyStateData struct {
	ChallengeID  string            `json:"challenge_id"`
	PoolID       string            `json:"pool_id"`
	Date         string            `json:"date"`
	LadderMS     []int64           `json:"ladder_ms"`
	Step         int               `json:"step"`
	Pattern      string            `json:"pattern"`
	Guesses      []string          `json:"guesses"`
	Solved       bool              `json:"solved"`
	Done         bool              `json:"done"`
	ClipURL      string            `json:"clip_url"`
	ClipLengthMS int64             `json:"clip_length_ms"`
	Rating       string            `json:"rating,omitempty"`
	HintKinds    []string          `json:"hint_kinds"`
	Hints        map[string]string `json:"hints"`
	Track        *lobby.Reveal     `json:"track,omitempty"`
	Verdict      string            `json:"verdict,omitempty"`
	ServerTimeMS int64             `json:"server_time_ms"`
}

func (s *session) onDaily(ctx context.Context, envelope Envelope) error {
	var data DailyData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	player, err := s.greeted()
	if err != nil {
		return err
	}
	if player.IsGuest {
		return errDailyGuest
	}
	if s.hub.daily == nil {
		return errNoDaily
	}
	view, err := s.playDaily(ctx, envelope.Type, player, data)
	if err != nil {
		return err
	}
	s.send(EventDailyState, s.dailyState(view, player.ID))
	return nil
}

func (s *session) playDaily(ctx context.Context, kind string, player lobby.Player, data DailyData) (daily.View, error) {
	switch kind {
	case TypeDailyGuess:
		return s.hub.daily.Guess(ctx, player, data.PoolID, data.Text)
	case TypeDailySkip:
		return s.hub.daily.Skip(ctx, player, data.PoolID)
	case TypeDailyHint:
		return s.hub.daily.Hint(ctx, player, data.PoolID, data.Kind)
	default:
		return s.hub.daily.State(ctx, player, data.PoolID)
	}
}

func (s *session) dailyState(view daily.View, playerID string) DailyStateData {
	item := strconv.Itoa(view.ClipIndex())
	token := s.hub.clips.Mint(RealmDaily, view.Challenge.ID, item, playerID)
	data := DailyStateData{
		ChallengeID:  view.Challenge.ID,
		PoolID:       view.Challenge.PoolID,
		Date:         view.Challenge.Date,
		LadderMS:     ladderMillis(),
		Step:         view.Attempt.Step,
		Pattern:      view.Attempt.Pattern,
		Guesses:      view.Attempt.Guesses,
		Solved:       view.Attempt.Solved,
		Done:         view.Done(),
		ClipURL:      "/clip/" + token,
		ClipLengthMS: view.ClipLength().Milliseconds(),
		Rating:       view.Challenge.Track.Rating,
		HintKinds:    view.Available(),
		Hints:        map[string]string{},
		Verdict:      view.Verdict,
		ServerTimeMS: millis(time.Now()),
	}
	for _, hint := range view.HintValues() {
		data.Hints[hint.Kind] = hint.Value
		if hint.Kind == "cover" {
			data.Hints[hint.Kind] = "/cover/" + token
		}
	}
	if view.Done() {
		reveal := view.Challenge.Track.Objective.Reveal()
		data.Track = &reveal
	}
	return data
}

func ladderMillis() []int64 {
	steps := make([]int64, 0, len(daily.Ladder))
	for _, length := range daily.Ladder {
		steps = append(steps, length.Milliseconds())
	}
	return steps
}

func dailyDistributionHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), boardTimeout)
		defer cancel()

		pool := r.URL.Query().Get("pool")
		if uuid.Validate(pool) != nil {
			http.Error(w, "pool must be an id", http.StatusBadRequest)
			return
		}
		date := time.Now().UTC().Format(time.DateOnly)
		challenge, ok, err := db.FindChallenge(ctx, deps.Pool, pool, date)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not find daily challenge", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		if !ok {
			writeJSON(w, http.StatusOK, db.Distribution{Solved: []db.DailyBucket{}})
			return
		}
		dist, err := db.DailyDistribution(ctx, deps.Pool, challenge.ID)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read daily distribution", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, dist)
	}
}

func dailyBoardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), boardTimeout)
		defer cancel()

		filter, err := parseFilter(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		filter, err = friendsFilter(r, deps, filter)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		limit, offset := page(r)
		board, err := db.DailyBoard(ctx, deps.Pool, filter, len(daily.Ladder), limit, offset)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read daily board", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, board)
	}
}

func dailyHistoryHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), boardTimeout)
		defer cancel()

		me, err := requireMember(r, deps)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		filter, err := parseFilter(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		limit, offset := page(r)
		history, err := db.DailyHistory(ctx, deps.Pool, me.ID, filter, len(daily.Ladder), limit, offset)
		if err != nil {
			deps.Log.ErrorContext(ctx, "could not read daily history", "error", err)
			http.Error(w, "lookup failed", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, history)
	}
}
