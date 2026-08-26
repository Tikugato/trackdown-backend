package lobby

import (
	"context"
	"time"
)

const attachTimeout = 5 * time.Second

type joinCommand struct {
	player Player
	reply  chan error
}

func (c joinCommand) apply(l *Lobby) {
	arrived := l.seat(c.player)
	l.cancelReap()
	if arrived {
		l.emit(PlayerJoined{PlayerID: c.player.ID, Name: c.player.Name, Colour: c.player.Colour, Avatar: c.player.Avatar, Account: c.player.Account()})
	}
	c.reply <- nil
}

type leaveCommand struct {
	playerID string
	reason   string
	reply    chan error
}

func (c leaveCommand) apply(l *Lobby) {
	c.reply <- l.onLeave(c.playerID, c.reason)
}

type attachHintCommand struct {
	songID string
	hint   Hint
	reply  chan error
}

func (c attachHintCommand) apply(l *Lobby) {
	for i := range l.tracks {
		if l.tracks[i].SongID == c.songID {
			l.tracks[i].Objective = l.tracks[i].Objective.WithHint(c.hint)
		}
	}
	if l.round != nil && l.round.track.SongID == c.songID {
		l.round.track.Objective = l.round.track.Objective.WithHint(c.hint)
	}
	c.reply <- nil
}

type settingsCommand struct {
	playerID string
	settings Settings
	reply    chan error
}

func (c settingsCommand) apply(l *Lobby) {
	c.reply <- l.onSettings(c.playerID, c.settings)
}

type startCommand struct {
	playerID string
	tracks   []Track
	seed     string
	poolSize int
	reply    chan startReply
}

type startReply struct {
	prepare context.Context
	err     error
}

func (c startCommand) apply(l *Lobby) {
	prepare, err := l.onStart(c.playerID, c.tracks, c.seed, c.poolSize)
	c.reply <- startReply{prepare: prepare, err: err}
}

type guessCommand struct {
	playerID string
	text     string
	reply    chan guessReply
}

type guessReply struct {
	result GuessResult
	err    error
}

func (c guessCommand) apply(l *Lobby) {
	result, err := l.onGuess(c.playerID, c.text)
	c.reply <- guessReply{result: result, err: err}
}

type chatCommand struct {
	playerID string
	text     string
	reply    chan error
}

func (c chatCommand) apply(l *Lobby) {
	c.reply <- l.onChat(c.playerID, c.text)
}

type hintCommand struct {
	playerID string
	kind     string
	reply    chan error
}

func (c hintCommand) apply(l *Lobby) {
	c.reply <- l.onHint(c.playerID, c.kind)
}

type skipCommand struct {
	playerID string
	reply    chan error
}

func (c skipCommand) apply(l *Lobby) {
	c.reply <- l.onSkip(c.playerID)
}

type snapshotCommand struct {
	reply chan Snapshot
}

func (c snapshotCommand) apply(l *Lobby) {
	c.reply <- l.snapshot()
}

type subscribeCommand struct {
	reply chan subscription
}

type subscription struct {
	events <-chan Event
	cancel func()
}

func (c subscribeCommand) apply(l *Lobby) {
	id := l.nextSub
	l.nextSub++
	channel := make(chan Event, eventBuffer)
	l.subs[id] = channel
	c.reply <- subscription{events: channel, cancel: func() { l.unsubscribe(id) }}
}

type unsubscribeCommand struct {
	id uint64
}

func (c unsubscribeCommand) apply(l *Lobby) {
	if channel, ok := l.subs[c.id]; ok {
		close(channel)
		delete(l.subs, c.id)
	}
}

type mediaCommand struct {
	roundID  string
	playerID string
	reply    chan mediaReply
}

type mediaReply struct {
	spec RoundMedia
	err  error
}

func (c mediaCommand) apply(l *Lobby) {
	spec, err := l.mediaFor(c.roundID, c.playerID)
	c.reply <- mediaReply{spec: spec, err: err}
}

type seatedCommand struct {
	playerID string
	reply    chan bool
}

func (c seatedCommand) apply(l *Lobby) {
	seated, ok := l.players[c.playerID]
	c.reply <- ok && seated.links > 0
}

type profileCommand struct {
	player Player
	reply  chan error
}

func (c profileCommand) apply(l *Lobby) {
	seated, ok := l.players[c.player.ID]
	if !ok {
		c.reply <- ErrUnknownPlayer
		return
	}
	if c.player.Name != "" {
		seated.Name = c.player.Name
	}
	if c.player.Colour != "" {
		seated.Colour = c.player.Colour
	}
	l.emit(PlayerUpdated{PlayerID: seated.ID, Name: seated.Name, Colour: seated.Colour, Avatar: seated.Avatar, Account: seated.Account()})
	c.reply <- nil
}

func ask[T any](ctx context.Context, l *Lobby, build func(chan T) command) (T, error) {
	reply := make(chan T, 1)
	var none T
	if err := l.send(ctx, build(reply)); err != nil {
		return none, err
	}
	select {
	case answer := <-reply:
		return answer, nil
	case <-ctx.Done():
		return none, ctx.Err()
	case <-l.done:
		return none, ErrLobbyGone
	}
}

func (l *Lobby) request(ctx context.Context, build func(chan error) command) error {
	answer, err := ask(ctx, l, build)
	if err != nil {
		return err
	}
	return answer
}

func (l *Lobby) Join(ctx context.Context, player Player) error {
	return l.request(ctx, func(reply chan error) command { return joinCommand{player: player, reply: reply} })
}

func (l *Lobby) Leave(ctx context.Context, playerID, reason string) error {
	return l.request(ctx, func(reply chan error) command {
		return leaveCommand{playerID: playerID, reason: reason, reply: reply}
	})
}

func (l *Lobby) Start(ctx context.Context, playerID string, picker Picker, seed string) error {
	if seed == "" {
		seed = NewSeed()
	}
	picks := l.config.Picks()
	tracks, err := picker.Pick(ctx, picks, l.config.MaxRounds, seed)
	if err != nil {
		return err
	}
	counts, err := picker.Count(ctx, picks)
	if err != nil {
		return err
	}
	started, err := ask(ctx, l, func(reply chan startReply) command {
		return startCommand{playerID: playerID, tracks: tracks, seed: seed, poolSize: smallestPool(picks, counts), reply: reply}
	})
	if err != nil {
		return err
	}
	if started.err != nil {
		return started.err
	}
	if preparer, ok := picker.(Preparer); ok {
		go preparer.Prepare(started.prepare, tracks, l.AttachHint)
	}
	return nil
}

func smallestPool(picks []PoolPick, counts map[string]int) int {
	if len(picks) == 0 {
		return 0
	}
	smallest := counts[picks[0].ID]
	for _, pick := range picks[1:] {
		smallest = min(smallest, counts[pick.ID])
	}
	return smallest
}

func (l *Lobby) AttachHint(songID string, hint Hint) error {
	ctx, cancel := context.WithTimeout(context.Background(), attachTimeout)
	defer cancel()
	return l.request(ctx, func(reply chan error) command {
		return attachHintCommand{songID: songID, hint: hint, reply: reply}
	})
}

func (l *Lobby) UpdateSettings(ctx context.Context, playerID string, settings Settings) error {
	return l.request(ctx, func(reply chan error) command {
		return settingsCommand{playerID: playerID, settings: settings, reply: reply}
	})
}

func (l *Lobby) Hint(ctx context.Context, playerID, kind string) error {
	return l.request(ctx, func(reply chan error) command {
		return hintCommand{playerID: playerID, kind: kind, reply: reply}
	})
}

func (l *Lobby) Skip(ctx context.Context, playerID string) error {
	return l.request(ctx, func(reply chan error) command { return skipCommand{playerID: playerID, reply: reply} })
}

func (l *Lobby) UpdateProfile(ctx context.Context, player Player) error {
	return l.request(ctx, func(reply chan error) command { return profileCommand{player: player, reply: reply} })
}

func (l *Lobby) Guess(ctx context.Context, playerID, text string) (GuessResult, error) {
	answer, err := ask(ctx, l, func(reply chan guessReply) command {
		return guessCommand{playerID: playerID, text: text, reply: reply}
	})
	if err != nil {
		return GuessResult{}, err
	}
	return answer.result, answer.err
}

func (l *Lobby) Chat(ctx context.Context, playerID, text string) error {
	return l.request(ctx, func(reply chan error) command {
		return chatCommand{playerID: playerID, text: text, reply: reply}
	})
}

func (l *Lobby) Snapshot(ctx context.Context) (Snapshot, error) {
	return ask(ctx, l, func(reply chan Snapshot) command { return snapshotCommand{reply: reply} })
}

func (l *Lobby) Subscribe(ctx context.Context) (<-chan Event, func(), error) {
	made, err := ask(ctx, l, func(reply chan subscription) command { return subscribeCommand{reply: reply} })
	if err != nil {
		return nil, nil, err
	}
	return made.events, made.cancel, nil
}

func (l *Lobby) unsubscribe(id uint64) {
	select {
	case l.commands <- unsubscribeCommand{id: id}:
	case <-l.done:
	}
}

func (l *Lobby) MediaFor(ctx context.Context, roundID, playerID string) (RoundMedia, error) {
	answer, err := ask(ctx, l, func(reply chan mediaReply) command {
		return mediaCommand{roundID: roundID, playerID: playerID, reply: reply}
	})
	if err != nil {
		return RoundMedia{}, err
	}
	return answer.spec, answer.err
}

func (l *Lobby) Seated(ctx context.Context, playerID string) bool {
	seated, err := ask(ctx, l, func(reply chan bool) command { return seatedCommand{playerID: playerID, reply: reply} })
	return err == nil && seated
}
