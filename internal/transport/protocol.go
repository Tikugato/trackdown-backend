package transport

import (
	"encoding/json"
	"time"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type Envelope struct {
	Type string          `json:"type"`
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

const (
	TypeHello    = "hello"
	TypeCreate   = "create"
	TypeJoin     = "join"
	TypeLeave    = "leave"
	TypeStart    = "start"
	TypeGuess    = "guess"
	TypeChat     = "chat"
	TypeHint     = "hint"
	TypeSkip     = "skip"
	TypePing     = "ping"
	TypeSettings = "settings"
	TypeProfile  = "profile"
	TypeInvite   = "invite"
)

const (
	EventWelcome        = "welcome"
	EventPong           = "pong"
	EventLobby          = "lobby"
	EventPlayerJoined   = "player_joined"
	EventPlayerLeft     = "player_left"
	EventGameStarted    = "game_started"
	EventRoundStarted   = "round_started"
	EventSolved         = "solved"
	EventSkipVoted      = "skip_voted"
	EventChat           = "chat"
	EventGuessResult    = "guess_result"
	EventHint           = "hint"
	EventRoundEnded     = "round_ended"
	EventGameEnded      = "game_ended"
	EventError          = "error"
	EventLobbyClosed    = "lobby_closed"
	EventHostChanged    = "host_changed"
	EventIntermission   = "intermission"
	EventLobbySettings  = "lobby_settings"
	EventPlayerUpdated  = "player_updated"
	EventInvited        = "invited"
	EventFriendPresence = "friend_presence"
)

type HelloData struct {
	Name   string `json:"name"`
	Colour string `json:"colour,omitempty"`
	Resume string `json:"resume,omitempty"`
}

type ProfileData struct {
	Name   string `json:"name,omitempty"`
	Colour string `json:"colour,omitempty"`
}

type InviteData struct {
	PlayerID string `json:"player_id"`
}

type InvitedData struct {
	PlayerID string `json:"player_id"`
	Name     string `json:"name"`
	Code     string `json:"code"`
}

type FriendPresenceData struct {
	PlayerID string `json:"player_id"`
	Status
}

type JoinData struct {
	Code string `json:"code"`
}

type StartData struct {
	Seed string `json:"seed,omitempty"`
}

type TextData struct {
	Text string `json:"text"`
}

type HintData struct {
	Kind string `json:"kind"`
}

type PingData struct {
	ClientTimeMS int64 `json:"client_time_ms"`
}

type WelcomeData struct {
	PlayerID     string `json:"player_id"`
	Name         string `json:"name"`
	Account      string `json:"account"`
	Avatar       string `json:"avatar,omitempty"`
	Resume       string `json:"resume"`
	ServerTimeMS int64  `json:"server_time_ms"`
}

type PongData struct {
	ClientTimeMS int64 `json:"client_time_ms"`
	ServerTimeMS int64 `json:"server_time_ms"`
}

type PlayerData struct {
	PlayerID string `json:"player_id"`
	Name     string `json:"name,omitempty"`
	Colour   string `json:"colour,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Account  string `json:"account,omitempty"`
	Score    int    `json:"score"`
	Place    int    `json:"place"`
	Present  bool   `json:"present"`
	Reason   string `json:"reason,omitempty"`
}

type LobbyData struct {
	Code         string         `json:"code"`
	Status       lobby.Status   `json:"status"`
	HostID       string         `json:"host_id"`
	Settings     lobby.Settings `json:"settings"`
	Players      []PlayerData   `json:"players"`
	Round        *RoundData     `json:"round,omitempty"`
	ServerTimeMS int64          `json:"server_time_ms"`
}

type RoundData struct {
	RoundID      string      `json:"round_id"`
	Mask         *lobby.Mask `json:"mask,omitempty"`
	Ordinal      int         `json:"ordinal"`
	ClipURL      string      `json:"clip_url"`
	ClipLengthMS int64       `json:"clip_length_ms"`
	PlayAtMS     int64       `json:"play_at_ms"`
	DeadlineMS   int64       `json:"deadline_ms"`
	ServerTimeMS int64       `json:"server_time_ms"`
	Rating       string      `json:"rating,omitempty"`
}

type LobbySettingsData struct {
	Settings lobby.Settings `json:"settings"`
	By       string         `json:"by"`
}

type IntermissionData struct {
	NextOrdinal  int   `json:"next_ordinal"`
	ResumesAtMS  int64 `json:"resumes_at_ms"`
	ServerTimeMS int64 `json:"server_time_ms"`
}

type GameStartedData struct {
	Rounds int    `json:"rounds"`
	Seed   string `json:"seed"`
}

type SolvedData struct {
	PlayerID  string `json:"player_id"`
	Points    int    `json:"points"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Place     int    `json:"place"`
}

type ChatData struct {
	PlayerID string `json:"player_id"`
	Text     string `json:"text"`
}

type GuessResultData struct {
	Verdict   string `json:"verdict"`
	Points    int    `json:"points"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type HintEventData struct {
	Kind        string `json:"kind"`
	Value       string `json:"value"`
	RequestedBy string `json:"requested_by"`
}

type RoundEndedData struct {
	Ordinal int            `json:"ordinal"`
	Outcome string         `json:"outcome"`
	Scores  map[string]int `json:"scores"`
	Track   lobby.Reveal   `json:"track"`
}

type GameEndedData struct {
	Standings []PlayerData `json:"standings"`
}

type LobbyClosedData struct {
	Reason string `json:"reason"`
}

type ErrorData struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func millis(moment time.Time) int64 {
	return moment.UnixMilli()
}
