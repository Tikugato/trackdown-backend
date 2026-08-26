package lobby

import "time"

type Event interface {
	forLobby()
}

type PlayerJoined struct {
	PlayerID string
	Name     string
	Colour   string
	Avatar   string
	Account  string
}

type PlayerUpdated struct {
	PlayerID string
	Name     string
	Colour   string
	Avatar   string
	Account  string
}

type PlayerLeft struct {
	PlayerID string
	Reason   string
}

type GameStarted struct {
	Rounds int
	Seed   string
}

type RoundState struct {
	RoundID    string
	Mask       Mask
	Ordinal    int
	ClipOffset time.Duration
	ClipLength time.Duration
	PlayAt     time.Time
	Deadline   time.Time
	Rating     string
}

type RoundStarted struct {
	RoundState
}

type Said struct {
	PlayerID string
	Text     string
}

type Intermission struct {
	NextOrdinal int
	ResumesAt   time.Time
}

type SkipVoted struct {
	PlayerID string
}

type Solved struct {
	PlayerID string
	Points   int
	Elapsed  time.Duration
	Place    int
}

type HintRevealed struct {
	RoundID   string
	Kind      string
	Value     string
	Requested string
}

type RoundEnded struct {
	Ordinal int
	Outcome string
	Scores  map[string]int
	Track   Reveal
}

type GameEnded struct {
	Standings []Seat
}

type Seat struct {
	PlayerID string
	Name     string
	Colour   string
	Avatar   string
	Account  string
	Score    int
	Place    int
	Present  bool
}

type SettingsChanged struct {
	Settings Settings
	By       string
}

type HostChanged struct {
	PlayerID string
}

type LobbyClosed struct {
	Reason string
}

func (PlayerJoined) forLobby()    {}
func (PlayerUpdated) forLobby()   {}
func (PlayerLeft) forLobby()      {}
func (GameStarted) forLobby()     {}
func (RoundStarted) forLobby()    {}
func (Said) forLobby()            {}
func (Intermission) forLobby()    {}
func (Solved) forLobby()          {}
func (SkipVoted) forLobby()       {}
func (HintRevealed) forLobby()    {}
func (RoundEnded) forLobby()      {}
func (GameEnded) forLobby()       {}
func (SettingsChanged) forLobby() {}
func (HostChanged) forLobby()     {}
func (LobbyClosed) forLobby()     {}
