package lobby

import (
	"context"
	"math/rand/v2"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/tikugato/trackdown-backend/internal/matching"
)

type Snapshot struct {
	ID       string
	Code     string
	Status   Status
	Ordinal  int
	Host     string
	Settings Settings
	Players  []Seat
	Round    *RoundState
}

type RoundMedia struct {
	Source        string
	AudioHash     string
	Offset        time.Duration
	Length        time.Duration
	CoverURL      string
	CoverRevealed bool
}

func (l *Lobby) onLeave(playerID, reason string) error {
	seated, ok := l.players[playerID]
	if !ok {
		return ErrUnknownPlayer
	}
	if seated.links > 0 {
		seated.links--
	}
	if seated.links > 0 {
		return nil
	}
	l.emit(PlayerLeft{PlayerID: playerID, Reason: reason})
	if l.hostID == playerID {
		l.passHost()
	}
	if l.round != nil {
		l.finishIfSettled()
	}
	if l.round != nil {
		l.settleSkip()
	}
	l.holdOrReap()
	return nil
}

func (l *Lobby) holdOrReap() {
	if len(l.present()) > 0 {
		l.cancelReap()
		return
	}
	if l.reap != nil {
		return
	}
	grace := l.config.EmptyGrace
	if grace <= 0 {
		grace = defaultEmptyGrace
	}
	l.reap = l.scheduler.At(time.Now().Add(grace), func() {
		select {
		case l.reaps <- struct{}{}:
		default:
		}
	})
}

func (l *Lobby) cancelReap() {
	if l.reap == nil {
		return
	}
	l.reap()
	l.reap = nil
}

func (l *Lobby) onReap() {
	l.reap = nil
	if len(l.present()) > 0 {
		return
	}
	l.closeReason = "empty"
	l.Close()
}

func (l *Lobby) passHost() {
	for _, id := range l.present() {
		l.hostID = id
		l.emit(HostChanged{PlayerID: id})
		return
	}
}

func (l *Lobby) onSettings(playerID string, wanted Settings) error {
	if playerID != l.hostID {
		return ErrNotHost
	}
	if l.round != nil {
		return ErrRoundRunning
	}
	wanted = wanted.Normalized()
	if err := wanted.Validate(); err != nil {
		return err
	}
	l.config.Settings = wanted
	l.sink.LobbyEvent(LobbyEventRecord{
		LobbyID:  l.id,
		PlayerID: playerID,
		Kind:     "settings_changed",
		Detail:   wanted,
	})
	l.emit(SettingsChanged{Settings: wanted, By: playerID})
	return nil
}

func (l *Lobby) onStart(playerID string, tracks []Track, seed string, poolSize int) (context.Context, error) {
	if playerID != l.hostID {
		return nil, ErrNotHost
	}
	if l.status == StatusPlaying {
		return nil, ErrAlreadyPlaying
	}
	if len(l.present()) == 0 {
		return nil, ErrNoPlayers
	}
	if len(tracks) == 0 {
		return nil, ErrNoTracks
	}
	l.tracks = tracks
	l.status = StatusPlaying
	l.ordinal = 0
	l.gameID = uuid.Must(uuid.NewV7()).String()
	l.seed = seed
	l.smallestPool = poolSize
	l.offsets = RNGFor(seed)
	for _, seated := range l.players {
		seated.score = 0
	}
	l.stopPreparing()
	var prepare context.Context
	prepare, l.cancelPrepare = context.WithCancel(context.Background())
	l.flushChat()
	l.sink.GameStarted(l.gameRecord())
	l.emit(GameStarted{Rounds: len(tracks), Seed: seed})
	l.beginRound()
	return prepare, nil
}

func (l *Lobby) beginRound() {
	l.ordinal++
	track := l.tracks[l.ordinal-1]
	l.epoch++
	epoch := l.epoch
	playAt := time.Now().Add(l.config.LeadIn)
	for _, seated := range l.players {
		seated.lastGuess = time.Time{}
	}
	deadline := playAt.Add(l.config.GuessTime())

	l.round = &activeRound{
		id:         uuid.Must(uuid.NewV7()).String(),
		track:      track,
		ordinal:    l.ordinal,
		offset:     ClipOffset(l.offsets, track.Duration, l.config.ClipLength()),
		startedAt:  playAt,
		deadline:   deadline,
		epoch:      epoch,
		preparedAt: time.Now(),
		solved:     map[string]time.Duration{},
		points:     map[string]int{},
		places:     map[string]int{},
		wrong:      map[string]int{},
		near:       map[string]int{},
		revealed:   map[string]bool{},
		skips:      map[string]bool{},
	}
	l.round.cancel = l.scheduler.At(deadline, func() { l.fireDeadline(epoch) })
	l.emit(RoundStarted{RoundState: *l.roundState()})
}

func (l *Lobby) maskFor(track Track) Mask {
	if !l.config.MaskEnabled {
		return Mask{}
	}
	return track.Objective.Mask()
}

const ClipTailReserve = 15 * time.Second

func ClipOffset(rng *rand.Rand, duration, clip time.Duration) time.Duration {
	room := duration - clip - ClipTailReserve
	if room <= 0 {
		room = duration - clip
	}
	if room <= 0 {
		return 0
	}
	return time.Duration(rng.Int64N(int64(room)))
}

func (l *Lobby) onGuess(playerID, text string) (GuessResult, error) {
	seated, ok := l.players[playerID]
	if !ok {
		return GuessResult{}, ErrUnknownPlayer
	}
	if l.round == nil || l.status != StatusPlaying {
		return GuessResult{}, ErrNotPlaying
	}
	clean, err := CleanText(text)
	if err != nil {
		return GuessResult{}, err
	}
	now := time.Now()
	if now.Sub(seated.lastGuess) < guessCooldown {
		return GuessResult{}, ErrTooSoon
	}
	seated.lastGuess = now
	if _, done := l.round.solved[playerID]; done {
		return GuessResult{Verdict: matching.Hit.String()}, nil
	}
	return l.judge(seated, clean, now), nil
}

func (l *Lobby) judge(seated *participant, text string, now time.Time) GuessResult {
	verdict := l.round.track.Objective.Judge(text)
	l.recordGuess(seated.ID, text, verdict, now)
	switch verdict {
	case matching.Hit:
		return l.recordSolve(seated, now)
	case matching.NearMiss:
		l.round.near[seated.ID]++
	default:
		l.round.wrong[seated.ID]++
		l.emit(Said{PlayerID: seated.ID, Text: text})
	}
	return GuessResult{Verdict: verdict.String()}
}

func (l *Lobby) recordSolve(seated *participant, now time.Time) GuessResult {
	elapsed := max(0, now.Sub(l.round.startedAt))
	place := len(l.round.solved) + 1
	points := award(l.config.Mode, elapsed.Seconds(), l.config.GuessTime().Seconds(), l.round.wrong[seated.ID], place)

	l.round.solved[seated.ID] = elapsed
	l.round.points[seated.ID] = points
	l.round.places[seated.ID] = place
	seated.score += points
	l.emit(Solved{PlayerID: seated.ID, Points: points, Elapsed: elapsed, Place: place})

	if l.config.Mode == Bolt {
		l.endRound("solved")
	} else {
		l.finishIfSettled()
		if l.round != nil {
			l.settleSkip()
		}
	}
	return GuessResult{Verdict: matching.Hit.String(), Points: points, Elapsed: elapsed}
}

func (l *Lobby) finishIfSettled() {
	here := l.present()
	if len(here) == 0 {
		l.endRound("aborted")
		return
	}
	for _, id := range here {
		if _, done := l.round.solved[id]; !done {
			return
		}
	}
	l.endRound("solved")
}

func (l *Lobby) onHint(playerID, kind string) error {
	if _, ok := l.players[playerID]; !ok {
		return ErrUnknownPlayer
	}
	if l.round == nil || l.status != StatusPlaying {
		return ErrNotPlaying
	}
	if _, done := l.round.solved[playerID]; done {
		return nil
	}
	if !l.config.HintsEnabled || l.round.revealed[kind] {
		return nil
	}
	for _, hint := range l.round.track.Objective.Hints() {
		if hint.Kind != kind {
			continue
		}
		l.round.revealed[kind] = true
		l.round.hintLog = append(l.round.hintLog, HintRecord{Kind: hint.Kind, PlayerID: playerID, RevealedAt: time.Now()})
		l.emit(HintRevealed{RoundID: l.round.id, Kind: hint.Kind, Value: hint.Value, Requested: playerID})
		return nil
	}
	return nil
}

func (l *Lobby) onSkip(playerID string) error {
	if _, ok := l.players[playerID]; !ok {
		return ErrUnknownPlayer
	}
	if l.round == nil || l.status != StatusPlaying {
		return ErrNotPlaying
	}
	if l.round.skips[playerID] || !slices.Contains(l.skipVoters(), playerID) {
		return nil
	}
	l.round.skips[playerID] = true
	l.emit(SkipVoted{PlayerID: playerID})
	l.settleSkip()
	return nil
}

func (l *Lobby) skipVoters() []string {
	voters := l.present()
	if l.config.Mode == Bolt {
		return voters
	}
	return slices.DeleteFunc(voters, func(id string) bool {
		_, done := l.round.solved[id]
		return done
	})
}

func (l *Lobby) settleSkip() {
	voters := l.skipVoters()
	if len(voters) == 0 {
		return
	}
	for _, id := range voters {
		if !l.round.skips[id] {
			return
		}
	}
	l.endRound("skipped")
}

func (l *Lobby) onDeadline(epoch uint64) {
	if l.round == nil {
		if l.intermission != nil && l.epoch == epoch {
			l.intermission = nil
			l.resume()
		}
		return
	}
	if l.round.epoch == epoch {
		l.endRound("timeout")
	}
}

func (l *Lobby) endRound(outcome string) {
	if l.round == nil {
		return
	}
	if l.round.cancel != nil {
		l.round.cancel()
	}
	ordinal := l.round.ordinal
	reveal := l.round.track.Objective.Reveal()
	l.sink.RoundFinished(l.roundRecord(outcome, time.Now()))
	l.round = nil
	l.emit(RoundEnded{Ordinal: ordinal, Outcome: outcome, Scores: l.scores(), Track: reveal})
	l.pause()
}

func (l *Lobby) pause() {
	gap := l.config.Intermission()
	if gap <= 0 {
		l.resume()
		return
	}
	l.epoch++
	epoch := l.epoch
	resume := time.Now().Add(gap)
	l.intermission = l.scheduler.At(resume, func() { l.fireDeadline(epoch) })
	l.emit(Intermission{NextOrdinal: l.ordinal + 1, ResumesAt: resume})
}

func (l *Lobby) resume() {
	if l.gameOver() {
		l.endGame()
		return
	}
	l.beginRound()
}

func (l *Lobby) gameOver() bool {
	if len(l.present()) == 0 || l.ordinal >= len(l.tracks) {
		return true
	}
	for _, seated := range l.players {
		if seated.score >= l.config.PointsToWin {
			return true
		}
	}
	return false
}

func (l *Lobby) endGame() {
	standings := l.standings()
	l.flushChat()
	l.sink.GameFinished(GameSummary{
		GameID:      l.gameID,
		EndedAt:     time.Now(),
		RoundCount:  l.ordinal,
		PlayerCount: len(l.seating),
		PoolIDs:     l.config.PoolIDs,
		Standings:   standings,
	})
	l.stopPreparing()
	l.status = StatusOpen
	l.tracks = nil
	l.ordinal = 0
	l.emit(GameEnded{Standings: standings})
}

func (l *Lobby) scores() map[string]int {
	out := make(map[string]int, len(l.players))
	for id, seated := range l.players {
		out[id] = seated.score
	}
	return out
}

func (l *Lobby) standings() []Seat {
	table := make([]Seat, 0, len(l.seating))
	for _, id := range l.seating {
		seated := l.players[id]
		table = append(table, Seat{
			PlayerID: id,
			Name:     seated.Name,
			Colour:   seated.Colour,
			Avatar:   seated.Avatar,
			Account:  seated.Account(),
			Score:    seated.score,
			Present:  seated.links > 0,
		})
	}
	sort.SliceStable(table, func(a, b int) bool { return table[a].Score > table[b].Score })
	for i := range table {
		table[i].Place = i + 1
	}
	return table
}

func (l *Lobby) snapshot() Snapshot {
	return Snapshot{
		ID:       l.id,
		Code:     l.code,
		Status:   l.status,
		Ordinal:  l.ordinal,
		Host:     l.hostID,
		Settings: l.config.Settings,
		Players:  l.standings(),
		Round:    l.roundState(),
	}
}

func (l *Lobby) roundState() *RoundState {
	if l.round == nil {
		return nil
	}
	return &RoundState{
		RoundID:    l.round.id,
		Mask:       l.maskFor(l.round.track),
		Ordinal:    l.round.ordinal,
		ClipOffset: l.round.offset,
		ClipLength: l.config.ClipLength(),
		PlayAt:     l.round.startedAt,
		Deadline:   l.round.deadline,
		Rating:     l.round.track.Rating,
	}
}

func (l *Lobby) mediaFor(roundID, playerID string) (RoundMedia, error) {
	if _, seated := l.players[playerID]; !seated {
		return RoundMedia{}, ErrUnknownPlayer
	}
	if l.round == nil || l.round.id != roundID {
		return RoundMedia{}, ErrNotPlaying
	}
	return RoundMedia{
		Source:        l.round.track.Source,
		AudioHash:     l.round.track.AudioHash,
		Offset:        l.round.offset,
		Length:        l.config.ClipLength(),
		CoverURL:      l.round.track.Objective.Reveal().CoverURL,
		CoverRevealed: l.round.revealed["cover"],
	}, nil
}
