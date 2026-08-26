package daily

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/lobby"
	"github.com/tikugato/trackdown-backend/internal/matching"
)

var Ladder = []time.Duration{
	100 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
	2 * time.Second,
	5 * time.Second,
	10 * time.Second,
}

const (
	markWrong   = "x"
	markSkipped = "-"
	markSolved  = "o"
	coverKind   = "cover"
	prepareWait = 30 * time.Second
)

var (
	ErrNoSuchPool       = errors.New("no pool with that id")
	ErrUnknownChallenge = errors.New("that daily is not running")
)

type Tracks interface {
	Pick(ctx context.Context, pools []lobby.PoolPick, count int, seed string) ([]lobby.Track, error)
	Track(ctx context.Context, poolID, songID string) (lobby.Track, error)
	RatingHint(ctx context.Context, track lobby.Track) (lobby.Hint, bool)
}

type Warmer interface {
	Warm(ctx context.Context, source, hash string) error
}

type Challenge struct {
	ID     string
	PoolID string
	Date   string
	Offset time.Duration
	Track  lobby.Track
}

type View struct {
	Challenge Challenge
	Attempt   db.Attempt
	Verdict   string
}

func (c Challenge) remainder() time.Duration {
	full := c.Track.Duration - c.Offset
	if last := Ladder[len(Ladder)-1]; full < last {
		return last
	}
	return full
}

func (v View) Done() bool {
	return v.Attempt.CompletedAt != nil
}

func (v View) ClipIndex() int {
	if v.Done() {
		return len(Ladder) - 1
	}
	return v.Attempt.Step
}

func (v View) ClipLength() time.Duration {
	if v.Done() {
		return v.Challenge.remainder()
	}
	return Ladder[v.ClipIndex()]
}

func (v View) Revealed(kind string) bool {
	return slices.Contains(v.Attempt.Hints, kind)
}

func (v View) Available() []string {
	offered := v.Challenge.Track.Objective.Hints()
	kinds := make([]string, 0, len(offered))
	for _, hint := range offered {
		kinds = append(kinds, hint.Kind)
	}
	return kinds
}

func (v View) HintValues() []lobby.Hint {
	var shown []lobby.Hint
	for _, hint := range v.Challenge.Track.Objective.Hints() {
		if v.Revealed(hint.Kind) {
			shown = append(shown, hint)
		}
	}
	return shown
}

type Service struct {
	pool   db.Queryer
	tracks Tracks
	audio  Warmer
	log    *slog.Logger
	mu     sync.Mutex
	held   map[string]*Challenge
}

func New(pool db.Queryer, tracks Tracks, audio Warmer, log *slog.Logger) *Service {
	return &Service{pool: pool, tracks: tracks, audio: audio, log: log, held: map[string]*Challenge{}}
}

func (s *Service) State(ctx context.Context, player lobby.Player, poolID string) (View, error) {
	challenge, err := s.today(ctx, poolID)
	if err != nil {
		return View{}, err
	}
	attempt, err := s.attemptOf(ctx, challenge.ID, player.ID)
	if err != nil {
		return View{}, err
	}
	return View{Challenge: challenge, Attempt: attempt}, nil
}

func (s *Service) Guess(ctx context.Context, player lobby.Player, poolID, text string) (View, error) {
	clean, err := lobby.CleanText(text)
	if err != nil {
		return View{}, err
	}
	view, err := s.State(ctx, player, poolID)
	if err != nil || view.Done() {
		return view, err
	}
	verdict := view.Challenge.Track.Objective.Judge(clean)
	view.Verdict = verdict.String()
	switch verdict {
	case matching.Hit:
		solve(&view.Attempt)
	case matching.NearMiss:
		return view, nil
	default:
		view.Attempt.Guesses = append(view.Attempt.Guesses, clean)
		burn(&view.Attempt, markWrong)
	}
	return view, s.save(ctx, player, view.Attempt)
}

func (s *Service) Skip(ctx context.Context, player lobby.Player, poolID string) (View, error) {
	view, err := s.State(ctx, player, poolID)
	if err != nil || view.Done() {
		return view, err
	}
	burn(&view.Attempt, markSkipped)
	return view, s.save(ctx, player, view.Attempt)
}

func (s *Service) Hint(ctx context.Context, player lobby.Player, poolID, kind string) (View, error) {
	view, err := s.State(ctx, player, poolID)
	if err != nil || view.Done() || view.Revealed(kind) || !slices.Contains(view.Available(), kind) {
		return view, err
	}
	view.Attempt.Hints = append(view.Attempt.Hints, kind)
	slices.Sort(view.Attempt.Hints)
	return view, s.save(ctx, player, view.Attempt)
}

func (s *Service) MediaFor(ctx context.Context, challengeID, item, playerID string) (lobby.RoundMedia, error) {
	index, err := strconv.Atoi(item)
	if err != nil || index < 0 || index >= len(Ladder) {
		return lobby.RoundMedia{}, ErrUnknownChallenge
	}
	challenge, ok := s.heldByID(challengeID)
	if !ok {
		return lobby.RoundMedia{}, ErrUnknownChallenge
	}
	attempt, err := s.attemptOf(ctx, challengeID, playerID)
	if err != nil {
		return lobby.RoundMedia{}, err
	}
	view := View{Challenge: challenge, Attempt: attempt}
	if index > view.ClipIndex() {
		return lobby.RoundMedia{}, ErrUnknownChallenge
	}
	length := Ladder[index]
	if view.Done() && index == len(Ladder)-1 {
		length = challenge.remainder()
	}
	return lobby.RoundMedia{
		Source:        challenge.Track.Source,
		AudioHash:     challenge.Track.AudioHash,
		Offset:        challenge.Offset,
		Length:        length,
		CoverURL:      challenge.Track.Objective.Reveal().CoverURL,
		CoverRevealed: view.Revealed(coverKind),
	}, nil
}

func solve(attempt *db.Attempt) {
	attempt.Solved = true
	attempt.Pattern += markSolved
	finish(attempt, attempt.Step)
}

func burn(attempt *db.Attempt, mark string) {
	attempt.Pattern += mark
	attempt.Step++
	if attempt.Step >= len(Ladder) {
		finish(attempt, len(Ladder)-1)
	}
}

func finish(attempt *db.Attempt, index int) {
	now := time.Now()
	attempt.ClipLengthMS = int(Ladder[index].Milliseconds())
	attempt.CompletedAt = &now
}

func (s *Service) attemptOf(ctx context.Context, challengeID, playerID string) (db.Attempt, error) {
	found, ok, err := db.FindAttempt(ctx, s.pool, challengeID, playerID)
	if err != nil {
		return db.Attempt{}, err
	}
	if !ok {
		return db.Attempt{ChallengeID: challengeID, PlayerID: playerID, Guesses: []string{}, Hints: []string{}}, nil
	}
	return found, nil
}

func (s *Service) save(ctx context.Context, player lobby.Player, attempt db.Attempt) error {
	if attempt.StartedAt.IsZero() {
		row := db.PlayerRow{ID: player.ID, Name: player.Name, Colour: player.Colour, IsGuest: player.IsGuest}
		if err := db.UpsertPlayers(ctx, s.pool, []db.PlayerRow{row}); err != nil {
			return err
		}
	}
	return db.SaveAttempt(ctx, s.pool, attempt)
}

func (s *Service) today(ctx context.Context, poolID string) (Challenge, error) {
	if uuid.Validate(poolID) != nil {
		return Challenge{}, ErrNoSuchPool
	}
	date := time.Now().UTC().Format(time.DateOnly)
	if held, ok := s.heldFor(poolID, date); ok {
		return held, nil
	}
	stored, err := s.ensureStored(ctx, poolID, date)
	if err != nil {
		return Challenge{}, err
	}
	track, err := s.tracks.Track(ctx, poolID, stored.SongID)
	if err != nil {
		return Challenge{}, fmt.Errorf("load daily track: %w", err)
	}
	challenge := Challenge{
		ID:     stored.ID,
		PoolID: poolID,
		Date:   date,
		Offset: time.Duration(stored.ClipOffsetMS) * time.Millisecond,
		Track:  track,
	}
	if s.keep(challenge) {
		go s.prepare(challenge)
	}
	return challenge, nil
}

func (s *Service) ensureStored(ctx context.Context, poolID, date string) (db.Challenge, error) {
	found, ok, err := db.FindChallenge(ctx, s.pool, poolID, date)
	if err != nil || ok {
		return found, err
	}
	seed := "daily:" + date + ":" + poolID
	picked, err := s.tracks.Pick(ctx, []lobby.PoolPick{{ID: poolID}}, 1, seed)
	if err != nil {
		return db.Challenge{}, ErrNoSuchPool
	}
	offset := lobby.ClipOffset(lobby.RNGFor(seed), picked[0].Duration, Ladder[len(Ladder)-1])
	made := db.Challenge{
		ID:           db.NewID(),
		PoolID:       poolID,
		SongID:       picked[0].SongID,
		Date:         date,
		ClipOffsetMS: int(offset.Milliseconds()),
	}
	if err := db.CreateChallenge(ctx, s.pool, made); err != nil {
		return db.Challenge{}, err
	}
	found, ok, err = db.FindChallenge(ctx, s.pool, poolID, date)
	if err == nil && !ok {
		err = ErrUnknownChallenge
	}
	return found, err
}

func (s *Service) heldFor(poolID, date string) (Challenge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, ok := s.held[poolID]
	if !ok || held.Date != date {
		return Challenge{}, false
	}
	return *held, true
}

func (s *Service) heldByID(challengeID string) (Challenge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, held := range s.held {
		if held.ID == challengeID {
			return *held, true
		}
	}
	return Challenge{}, false
}

func (s *Service) keep(challenge Challenge) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if held, ok := s.held[challenge.PoolID]; ok && held.Date == challenge.Date {
		return false
	}
	s.held[challenge.PoolID] = &challenge
	return true
}

func (s *Service) prepare(challenge Challenge) {
	ctx, cancel := context.WithTimeout(context.Background(), prepareWait)
	defer cancel()
	if s.audio != nil {
		if err := s.audio.Warm(ctx, challenge.Track.Source, challenge.Track.AudioHash); err != nil {
			s.log.WarnContext(ctx, "could not warm the daily clip", "pool", challenge.PoolID, "error", err)
		}
	}
	hint, ok := s.tracks.RatingHint(ctx, challenge.Track)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if held, ok := s.held[challenge.PoolID]; ok && held.ID == challenge.ID {
		held.Track.Objective = held.Track.Objective.WithHint(hint)
	}
}
