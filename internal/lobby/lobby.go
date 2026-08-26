package lobby

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"time"
)

const (
	guessCooldown     = 400 * time.Millisecond
	defaultEmptyGrace = 60 * time.Second
	timerBuffer       = 8
	eventBuffer       = 64
)

var (
	ErrLobbyGone      = errors.New("lobby is gone")
	ErrAlreadyPlaying = errors.New("a game is already running")
	ErrNotPlaying     = errors.New("no round is running")
	ErrNoPlayers      = errors.New("lobby has no players")
	ErrNotHost        = errors.New("only the host can do that")
	ErrTooSoon        = errors.New("guessing too fast")
	ErrUnknownPlayer  = errors.New("player is not in this lobby")
	ErrNoTracks       = errors.New("no tracks to play")
	ErrRoundRunning   = errors.New("settings cannot change during a round")
	ErrMidRound       = errors.New("a round is running, guess instead")
	ErrEmptyText      = errors.New("nothing to send")
	ErrTooLong        = errors.New("that is too long")
)

type Status string

const (
	StatusOpen    Status = "open"
	StatusPlaying Status = "playing"
	StatusClosed  Status = "closed"
)

const (
	AccountGuest   = "guest"
	AccountDiscord = "discord"
)

type Player struct {
	ID             string
	Name           string
	Colour         string
	Avatar         string
	IsGuest        bool
	FriendsCanJoin bool
}

func (p Player) Account() string {
	if p.IsGuest {
		return AccountGuest
	}
	return AccountDiscord
}

type Config struct {
	Settings
	LeadIn     time.Duration
	EmptyGrace time.Duration
}

type GuessResult struct {
	Verdict string
	Points  int
	Elapsed time.Duration
}

type participant struct {
	Player
	score     int
	lastGuess time.Time
	links     int
}

type activeRound struct {
	id         string
	track      Track
	ordinal    int
	offset     time.Duration
	startedAt  time.Time
	deadline   time.Time
	epoch      uint64
	cancel     func()
	preparedAt time.Time
	solved     map[string]time.Duration
	points     map[string]int
	places     map[string]int
	wrong      map[string]int
	near       map[string]int
	revealed   map[string]bool
	hintsBy    map[string]int
	hintLog    []HintRecord
	skips      map[string]bool
	guesses    []GuessRecord
}

type command interface {
	apply(*Lobby)
}

type Lobby struct {
	id     string
	code   string
	config Config

	commands chan command
	timers   chan uint64
	reaps    chan struct{}
	done     chan struct{}
	closing  sync.Once

	scheduler *Scheduler
	log       *slog.Logger

	status        Status
	hostID        string
	players       map[string]*participant
	seating       []string
	tracks        []Track
	chat          []ChatRecord
	round         *activeRound
	ordinal       int
	epoch         uint64
	subs          map[uint64]chan Event
	nextSub       uint64
	gameID        string
	seed          string
	smallestPool  int
	offsets       *rand.Rand
	sink          Sink
	onClosed      func()
	closeReason   string
	intermission  func()
	reap          func()
	cancelPrepare context.CancelFunc
}

func newLobby(id, code string, config Config, host Player, scheduler *Scheduler, sink Sink, log *slog.Logger) *Lobby {
	l := &Lobby{
		id:        id,
		code:      code,
		config:    config,
		commands:  make(chan command),
		timers:    make(chan uint64, timerBuffer),
		reaps:     make(chan struct{}, 1),
		done:      make(chan struct{}),
		scheduler: scheduler,
		log:       log,
		status:    StatusOpen,
		hostID:    host.ID,
		players:   map[string]*participant{},
		subs:      map[uint64]chan Event{},
		sink:      sink,
	}
	l.seat(host)
	sink.LobbyOpened(LobbyRecord{LobbyID: id, Code: code, Host: host, Settings: config.Settings})
	go l.run()
	return l
}

func (l *Lobby) ID() string   { return l.id }
func (l *Lobby) Code() string { return l.code }

func (l *Lobby) run() {
	defer l.release()
	for {
		select {
		case c := <-l.commands:
			if l.guard(func() { c.apply(l) }) {
				return
			}
		case epoch := <-l.timers:
			if l.guard(func() { l.onDeadline(epoch) }) {
				return
			}
		case <-l.reaps:
			if l.guard(l.onReap) {
				return
			}
		case <-l.done:
			return
		}
	}
}

func (l *Lobby) guard(step func()) (collapsed bool) {
	defer func() {
		problem := recover()
		if problem == nil {
			return
		}
		collapsed = true
		l.log.Error("lobby panicked, closing it",
			"lobby", l.id,
			"panic", fmt.Sprint(problem),
			"stack", string(debug.Stack()))
		l.closeReason = "internal error"
		l.Close()
	}()
	step()
	return false
}

func (l *Lobby) Close() {
	l.closing.Do(func() { close(l.done) })
}

func (l *Lobby) release() {
	if l.round != nil && l.round.cancel != nil {
		l.round.cancel()
	}
	l.settleIntermission()
	if l.reap != nil {
		l.reap()
	}
	l.stopPreparing()
	l.flushChat()
	if l.closeReason == "" {
		l.closeReason = "closed"
	}
	l.emit(LobbyClosed{Reason: l.closeReason})
	for id, sub := range l.subs {
		close(sub)
		delete(l.subs, id)
	}
	l.status = StatusClosed
	if l.onClosed != nil {
		go l.onClosed()
	}
}

func (l *Lobby) settleIntermission() {
	if l.intermission == nil {
		return
	}
	l.intermission()
	l.intermission = nil
	if l.gameOver() {
		l.endGame()
	}
}

func (l *Lobby) stopPreparing() {
	if l.cancelPrepare == nil {
		return
	}
	l.cancelPrepare()
	l.cancelPrepare = nil
}

func (l *Lobby) send(ctx context.Context, c command) error {
	select {
	case l.commands <- c:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
		return ErrLobbyGone
	}
}

func (l *Lobby) seat(p Player) bool {
	if existing, ok := l.players[p.ID]; ok {
		existing.links++
		existing.Name = p.Name
		existing.Avatar = p.Avatar
		return existing.links == 1
	}
	l.players[p.ID] = &participant{Player: p, links: 1}
	l.seating = append(l.seating, p.ID)
	return true
}

func (l *Lobby) present() []string {
	var here []string
	for _, id := range l.seating {
		if l.players[id] != nil && l.players[id].links > 0 {
			here = append(here, id)
		}
	}
	return here
}

func (l *Lobby) emit(event Event) {
	for id, sub := range l.subs {
		select {
		case sub <- event:
		default:
			l.log.Warn("lobby subscriber fell behind, dropping event", "lobby", l.id, "subscriber", id)
		}
	}
}

func (l *Lobby) fireDeadline(epoch uint64) {
	select {
	case l.timers <- epoch:
	default:
	}
}
