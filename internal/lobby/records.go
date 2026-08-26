package lobby

import (
	"time"

	"github.com/tikugato/trackdown-backend/internal/matching"
)

const maxRecordedGuesses = 20

type GuessRecord struct {
	PlayerID  string
	Text      string
	Correct   bool
	NearMiss  bool
	CharCount int
	Elapsed   time.Duration
	SentAt    time.Time
}

type HintRecord struct {
	Kind       string
	PlayerID   string
	RevealedAt time.Time
}

type ResultRecord struct {
	PlayerID     string
	Correct      bool
	Solved       time.Duration
	WrongGuesses int
	NearMisses   int
	Points       int
	Placement    int
	Hints        int
	SkipVoted    bool
	Speed        float64
}

type GameRecord struct {
	LobbyID      string
	LobbyCode    string
	HostID       string
	GameID       string
	Mode         Mode
	ConfigHash   string
	Seed         string
	PoolIDs      []string
	Players      []Player
	Settings     Settings
	SmallestPool int
	StartedAt    time.Time
}

type RoundRecord struct {
	GameID     string
	RoundID    string
	SongID     string
	PoolID     string
	Ordinal    int
	ClipOffset time.Duration
	ClipLength time.Duration
	PreparedAt time.Time
	StartedAt  time.Time
	EndedAt    time.Time
	Outcome    string
	Results    []ResultRecord
	Guesses    []GuessRecord
	Hints      []HintRecord
}

type GameSummary struct {
	GameID      string
	EndedAt     time.Time
	RoundCount  int
	PlayerCount int
	PoolIDs     []string
	Standings   []Seat
}

type LobbyRecord struct {
	LobbyID  string
	Code     string
	Host     Player
	Settings Settings
}

type LobbyEventRecord struct {
	LobbyID  string
	PlayerID string
	Kind     string
	Detail   Settings
}

type ChatRecord struct {
	PlayerID string
	Text     string
	SentAt   time.Time
}

type LobbyChatRecord struct {
	LobbyID  string
	Messages []ChatRecord
}

type Sink interface {
	LobbyOpened(LobbyRecord)
	LobbyEvent(LobbyEventRecord)
	LobbyChat(LobbyChatRecord)
	GameStarted(GameRecord)
	RoundFinished(RoundRecord)
	GameFinished(GameSummary)
}

type discard struct{}

func (discard) LobbyOpened(LobbyRecord)     {}
func (discard) LobbyEvent(LobbyEventRecord) {}
func (discard) LobbyChat(LobbyChatRecord)   {}
func (discard) GameStarted(GameRecord)      {}
func (discard) RoundFinished(RoundRecord)   {}
func (discard) GameFinished(GameSummary)    {}

func (l *Lobby) gameRecord() GameRecord {
	return GameRecord{
		LobbyID:      l.id,
		LobbyCode:    l.code,
		HostID:       l.hostID,
		GameID:       l.gameID,
		Mode:         l.config.Mode,
		ConfigHash:   l.config.Hash(),
		Seed:         l.seed,
		PoolIDs:      l.config.PoolIDs,
		Players:      l.roster(),
		Settings:     l.config.Settings,
		SmallestPool: l.smallestPool,
		StartedAt:    time.Now(),
	}
}

func (l *Lobby) roster() []Player {
	roster := make([]Player, 0, len(l.seating))
	for _, id := range l.seating {
		roster = append(roster, l.players[id].Player)
	}
	return roster
}

func (l *Lobby) roundRecord(outcome string, ended time.Time) RoundRecord {
	return RoundRecord{
		GameID:     l.gameID,
		RoundID:    l.round.id,
		SongID:     l.round.track.SongID,
		PoolID:     l.round.track.PoolID,
		Ordinal:    l.round.ordinal,
		ClipOffset: l.round.offset,
		ClipLength: l.config.ClipLength(),
		PreparedAt: l.round.preparedAt,
		StartedAt:  l.round.startedAt,
		EndedAt:    ended,
		Outcome:    outcome,
		Results:    l.results(),
		Guesses:    l.round.guesses,
		Hints:      l.round.hintLog,
	}
}

func (l *Lobby) results() []ResultRecord {
	results := make([]ResultRecord, 0, len(l.players))
	for _, id := range l.seating {
		solved, correct := l.round.solved[id]
		results = append(results, ResultRecord{
			PlayerID:     id,
			Correct:      correct,
			Solved:       solved,
			WrongGuesses: l.round.wrong[id],
			NearMisses:   l.round.near[id],
			Points:       l.round.points[id],
			Placement:    l.round.places[id],
			Hints:        l.round.hintsBy[id],
			SkipVoted:    l.round.skips[id],
			Speed:        l.speedOf(correct, solved),
		})
	}
	return results
}

func (l *Lobby) speedOf(correct bool, solved time.Duration) float64 {
	if !correct {
		return 0
	}
	return speedFactor(solved.Seconds(), l.config.GuessTime().Seconds())
}

func (l *Lobby) recordGuess(playerID, text string, verdict matching.Verdict, now time.Time) {
	if l.countFor(playerID) >= maxRecordedGuesses {
		return
	}
	l.round.guesses = append(l.round.guesses, GuessRecord{
		PlayerID:  playerID,
		Text:      text,
		Correct:   verdict == matching.Hit,
		NearMiss:  verdict == matching.NearMiss,
		CharCount: len([]rune(text)),
		Elapsed:   max(0, now.Sub(l.round.startedAt)),
		SentAt:    now,
	})
}

func (l *Lobby) countFor(playerID string) int {
	count := 0
	for _, guess := range l.round.guesses {
		if guess.PlayerID == playerID {
			count++
		}
	}
	return count
}
