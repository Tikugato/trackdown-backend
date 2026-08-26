package transport

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	writeBuffer       = 64
	messagesPerSecond = 30
	leaveTimeout      = 2 * time.Second
	writeTimeout      = 10 * time.Second
	heartbeat         = 25 * time.Second
)

var (
	ErrTooChatty = errors.New("too many messages, slow down")
	errNoHello   = errors.New("say hello first")
	errNoLobby   = errors.New("join a lobby first")
)

type session struct {
	hub  *Hub
	conn *websocket.Conn

	writes  chan Envelope
	once    sync.Once
	traffic *limiter

	member lobby.Player

	mu        sync.Mutex
	player    lobby.Player
	resume    string
	current   *lobby.Lobby
	stop      func()
	presentAs string
}

func newSession(hub *Hub, conn *websocket.Conn, member lobby.Player) *session {
	return &session{
		hub:     hub,
		conn:    conn,
		member:  member,
		writes:  make(chan Envelope, writeBuffer),
		traffic: newLimiter(messagesPerSecond, time.Second),
	}
}

func (s *session) close() {
	s.once.Do(func() {
		s.leaveCurrent("disconnected")
		if id := s.present(); id != "" {
			s.hub.presence.depart(s, id)
			s.hub.markSeen(id)
		}
		s.conn.Close(websocket.StatusNormalClosure, "")
	})
}

func (s *session) present() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.presentAs
}

func (s *session) announce(ctx context.Context, player lobby.Player) {
	next := ""
	if !player.IsGuest {
		next = player.ID
	}
	s.mu.Lock()
	previous := s.presentAs
	s.presentAs = next
	s.mu.Unlock()
	if previous == next {
		return
	}
	if previous != "" {
		s.hub.presence.depart(s, previous)
	}
	if next != "" {
		s.hub.presence.arrive(s, player, s.hub.friendsOf(ctx, next))
		s.hub.markSeen(next)
	}
}

func (s *session) writeLoop(ctx context.Context) {
	defer s.conn.CloseNow()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		select {
		case envelope := <-s.writes:
			if err := s.timed(ctx, func(ctx context.Context) error { return wsjson.Write(ctx, s.conn, envelope) }); err != nil {
				return
			}
		case <-beat.C:
			if err := s.timed(ctx, s.conn.Ping); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *session) timed(ctx context.Context, step func(context.Context) error) error {
	bounded, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return step(bounded)
}

func (s *session) readLoop(ctx context.Context) {
	for {
		var envelope Envelope
		if err := wsjson.Read(ctx, s.conn, &envelope); err != nil {
			return
		}
		if !s.traffic.allow("session") {
			s.fail(envelope.ID, ErrTooChatty)
			continue
		}
		if err := s.handle(ctx, envelope); err != nil {
			s.fail(envelope.ID, err)
		}
	}
}

func (s *session) handle(ctx context.Context, envelope Envelope) error {
	switch envelope.Type {
	case TypeHello:
		return s.onHello(ctx, envelope)
	case TypePing:
		return s.onPing(envelope)
	case TypeCreate:
		return s.onCreate(ctx, envelope)
	case TypeJoin:
		return s.onJoin(ctx, envelope)
	case TypeLeave:
		s.leaveCurrent("left")
		return nil
	case TypeStart:
		return s.onStart(ctx, envelope)
	case TypeGuess:
		return s.onGuess(ctx, envelope)
	case TypeChat:
		return s.onChat(ctx, envelope)
	case TypeHint:
		return s.onHint(ctx, envelope)
	case TypeSkip:
		return s.onSkip(ctx)
	case TypeSettings:
		return s.onSettings(ctx, envelope)
	case TypeProfile:
		return s.onProfile(ctx, envelope)
	case TypeInvite:
		return s.onInvite(envelope)
	case TypeDaily, TypeDailyGuess, TypeDailySkip, TypeDailyHint:
		return s.onDaily(ctx, envelope)
	default:
		return errors.New("unknown message type " + envelope.Type)
	}
}

func (s *session) send(kind string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		s.hub.log.Error("could not encode outbound message", "type", kind, "error", err)
		return
	}
	select {
	case s.writes <- Envelope{Type: kind, Data: data}:
	default:
		s.hub.log.Warn("client fell behind, dropping message", "type", kind)
	}
}

func (s *session) fail(id string, err error) {
	data, _ := json.Marshal(ErrorData{Code: "rejected", Message: err.Error()})
	select {
	case s.writes <- Envelope{Type: EventError, ID: id, Data: data}:
	default:
	}
}

func (s *session) onHello(ctx context.Context, envelope Envelope) error {
	var data HelloData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	player, token := s.hub.identity.resolve(s.member, data)
	s.mu.Lock()
	s.player, s.resume = player, token
	s.mu.Unlock()

	s.send(EventWelcome, WelcomeData{
		PlayerID:     player.ID,
		Name:         player.Name,
		Account:      player.Account(),
		Avatar:       player.Avatar,
		Resume:       token,
		ServerTimeMS: millis(time.Now()),
	})
	s.announce(ctx, player)
	return nil
}

func (s *session) onPing(envelope Envelope) error {
	var data PingData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	s.send(EventPong, PongData{ClientTimeMS: data.ClientTimeMS, ServerTimeMS: millis(time.Now())})
	return nil
}

func (s *session) who() lobby.Player {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.player
}

func (s *session) greeted() (lobby.Player, error) {
	player := s.who()
	if player.ID == "" {
		return lobby.Player{}, errNoHello
	}
	return player, nil
}

func (s *session) joined() *lobby.Lobby {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

func (s *session) inLobby() (*lobby.Lobby, error) {
	target := s.joined()
	if target == nil {
		return nil, errNoLobby
	}
	return target, nil
}

func (s *session) onCreate(ctx context.Context, envelope Envelope) error {
	var wanted lobby.Settings
	if err := json.Unmarshal(envelope.Data, &wanted); err != nil {
		return err
	}
	player, err := s.greeted()
	if err != nil {
		return err
	}
	made, err := s.hub.registry.Create(s.configFor(wanted), player)
	if err != nil {
		return err
	}
	return s.attach(ctx, made)
}

func (s *session) configFor(wanted lobby.Settings) lobby.Config {
	return lobby.Config{Settings: wanted, LeadIn: s.hub.leadIn, EmptyGrace: s.hub.emptyGrace}
}

func (s *session) onJoin(ctx context.Context, envelope Envelope) error {
	var data JoinData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	player, err := s.greeted()
	if err != nil {
		return err
	}
	found, ok := s.hub.registry.ByCode(data.Code)
	if !ok {
		return errors.New("no lobby with code " + data.Code)
	}
	if s.joined() == found {
		return s.attach(ctx, found)
	}
	if err := found.Join(ctx, player); err != nil {
		return err
	}
	return s.attach(ctx, found)
}

func (s *session) attach(ctx context.Context, target *lobby.Lobby) error {
	if s.joined() == target {
		s.detach()
	} else {
		s.leaveCurrent("left")
	}

	events, cancel, err := target.Subscribe(context.Background())
	if err != nil {
		return err
	}
	snapshot, err := target.Snapshot(ctx)
	if err != nil {
		cancel()
		return err
	}
	s.sendLobby(target, snapshot)

	pumpCtx, stop := context.WithCancel(context.Background())
	go func() {
		defer cancel()
		s.pump(pumpCtx, events)
	}()

	s.mu.Lock()
	s.current, s.stop = target, stop
	s.mu.Unlock()
	s.hub.presence.moved(s.present(), target.Code())
	return nil
}

func (s *session) sendLobby(target *lobby.Lobby, snapshot lobby.Snapshot) {
	data := LobbyData{
		Code:         snapshot.Code,
		Status:       snapshot.Status,
		HostID:       snapshot.Host,
		Settings:     snapshot.Settings,
		Players:      make([]PlayerData, 0, len(snapshot.Players)),
		ServerTimeMS: millis(time.Now()),
	}
	for _, seat := range snapshot.Players {
		data.Players = append(data.Players, seatData(seat))
	}
	if snapshot.Round != nil {
		data.Round = s.roundData(target, *snapshot.Round)
	}
	s.send(EventLobby, data)
}

func (s *session) roundData(target *lobby.Lobby, state lobby.RoundState) *RoundData {
	return &RoundData{
		RoundID:      state.RoundID,
		Mask:         maskData(state.Mask),
		Ordinal:      state.Ordinal,
		ClipURL:      "/clip/" + s.hub.clips.Mint(RealmLobby, target.ID(), state.RoundID, s.who().ID),
		ClipLengthMS: state.ClipLength.Milliseconds(),
		PlayAtMS:     millis(state.PlayAt),
		DeadlineMS:   millis(state.Deadline),
		ServerTimeMS: millis(time.Now()),
		Rating:       state.Rating,
	}
}

func (s *session) hintValue(hint lobby.HintRevealed) string {
	target := s.joined()
	if hint.Kind != "cover" || target == nil {
		return hint.Value
	}
	return "/cover/" + s.hub.clips.Mint(RealmLobby, target.ID(), hint.RoundID, s.who().ID)
}

func maskData(mask lobby.Mask) *lobby.Mask {
	if mask.Title == 0 {
		return nil
	}
	return &mask
}

func (s *session) detach() *lobby.Lobby {
	s.mu.Lock()
	target, stop := s.current, s.stop
	s.current, s.stop = nil, nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	return target
}

func (s *session) leaveCurrent(reason string) {
	target := s.detach()
	if target == nil {
		return
	}
	s.hub.presence.moved(s.present(), "")
	ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
	defer cancel()
	target.Leave(ctx, s.who().ID, reason)
}

func (s *session) onStart(ctx context.Context, envelope Envelope) error {
	var data StartData
	if len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			return err
		}
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	return target.Start(ctx, s.who().ID, s.hub.picker, data.Seed)
}

func (s *session) onGuess(ctx context.Context, envelope Envelope) error {
	var data TextData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	result, err := target.Guess(ctx, s.who().ID, data.Text)
	if err != nil {
		return err
	}
	s.send(EventGuessResult, GuessResultData{
		Verdict:   result.Verdict,
		Points:    result.Points,
		ElapsedMS: result.Elapsed.Milliseconds(),
	})
	return nil
}

func (s *session) onChat(ctx context.Context, envelope Envelope) error {
	var data TextData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	return target.Chat(ctx, s.who().ID, data.Text)
}

func (s *session) onHint(ctx context.Context, envelope Envelope) error {
	var data HintData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	return target.Hint(ctx, s.who().ID, data.Kind)
}

func (s *session) onSettings(ctx context.Context, envelope Envelope) error {
	var wanted lobby.Settings
	if err := json.Unmarshal(envelope.Data, &wanted); err != nil {
		return err
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	return target.UpdateSettings(ctx, s.who().ID, wanted)
}

func (s *session) onSkip(ctx context.Context) error {
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	return target.Skip(ctx, s.who().ID)
}

func (s *session) onProfile(ctx context.Context, envelope Envelope) error {
	var data ProfileData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	player, err := s.greeted()
	if err != nil {
		return err
	}
	if colour := cleanColour(data.Colour); colour != "" {
		player.Colour = colour
	}
	if data.Name != "" && player.IsGuest {
		player.Name = data.Name
	}
	s.mu.Lock()
	s.player = player
	s.mu.Unlock()

	if target := s.joined(); target != nil {
		return target.UpdateProfile(ctx, player)
	}
	return nil
}

func (s *session) pump(ctx context.Context, events <-chan lobby.Event) {
	for {
		select {
		case event, open := <-events:
			if !open {
				s.dropLobby()
				return
			}
			s.forward(event)
		case <-ctx.Done():
			return
		}
	}
}

func (s *session) dropLobby() {
	s.mu.Lock()
	s.current, s.stop = nil, nil
	s.mu.Unlock()
	s.hub.presence.moved(s.present(), "")
}

func (s *session) onInvite(envelope Envelope) error {
	var data InviteData
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		return err
	}
	player, err := s.greeted()
	if err != nil {
		return err
	}
	if player.IsGuest {
		return errors.New("log in with Discord to invite friends")
	}
	target, err := s.inLobby()
	if err != nil {
		return err
	}
	if !s.hub.presence.invite(player, data.PlayerID, target.Code()) {
		return errors.New("that friend is not online")
	}
	return nil
}

func (s *session) forward(event lobby.Event) {
	switch typed := event.(type) {
	case lobby.PlayerJoined:
		s.send(EventPlayerJoined, PlayerData{PlayerID: typed.PlayerID, Name: typed.Name, Colour: typed.Colour, Avatar: typed.Avatar, Account: typed.Account, Present: true})
	case lobby.PlayerUpdated:
		s.send(EventPlayerUpdated, PlayerData{
			PlayerID: typed.PlayerID,
			Name:     typed.Name,
			Colour:   typed.Colour,
			Avatar:   typed.Avatar,
			Account:  typed.Account,
			Present:  true,
		})
	case lobby.PlayerLeft:
		s.send(EventPlayerLeft, PlayerData{PlayerID: typed.PlayerID, Reason: typed.Reason})
	case lobby.GameStarted:
		s.send(EventGameStarted, GameStartedData{Rounds: typed.Rounds, Seed: typed.Seed})
	case lobby.RoundStarted:
		s.forwardRound(typed)
	case lobby.Said:
		s.send(EventChat, ChatData{PlayerID: typed.PlayerID, Text: typed.Text})
	case lobby.SkipVoted:
		s.send(EventSkipVoted, PlayerData{PlayerID: typed.PlayerID})
	case lobby.Solved:
		s.send(EventSolved, SolvedData{
			PlayerID:  typed.PlayerID,
			Points:    typed.Points,
			ElapsedMS: typed.Elapsed.Milliseconds(),
			Place:     typed.Place,
		})
	case lobby.HintRevealed:
		s.send(EventHint, HintEventData{
			Kind:        typed.Kind,
			Value:       s.hintValue(typed),
			RequestedBy: typed.Requested,
		})
	case lobby.RoundEnded:
		s.send(EventRoundEnded, RoundEndedData{
			Ordinal: typed.Ordinal,
			Outcome: typed.Outcome,
			Scores:  typed.Scores,
			Track:   typed.Track,
		})
	case lobby.GameEnded:
		s.forwardStandings(typed)
	case lobby.Intermission:
		s.send(EventIntermission, IntermissionData{
			NextOrdinal:  typed.NextOrdinal,
			ResumesAtMS:  millis(typed.ResumesAt),
			ServerTimeMS: millis(time.Now()),
		})
	case lobby.SettingsChanged:
		s.send(EventLobbySettings, LobbySettingsData{Settings: typed.Settings, By: typed.By})
	case lobby.HostChanged:
		s.send(EventHostChanged, PlayerData{PlayerID: typed.PlayerID})
	case lobby.LobbyClosed:
		s.send(EventLobbyClosed, LobbyClosedData{Reason: typed.Reason})
	}
}

func (s *session) forwardRound(started lobby.RoundStarted) {
	if target := s.joined(); target != nil {
		s.send(EventRoundStarted, s.roundData(target, started.RoundState))
	}
}

func (s *session) forwardStandings(finished lobby.GameEnded) {
	data := GameEndedData{Standings: make([]PlayerData, 0, len(finished.Standings))}
	for _, seat := range finished.Standings {
		data.Standings = append(data.Standings, seatData(seat))
	}
	s.send(EventGameEnded, data)
}

func seatData(seat lobby.Seat) PlayerData {
	return PlayerData{
		PlayerID: seat.PlayerID,
		Name:     seat.Name,
		Colour:   seat.Colour,
		Avatar:   seat.Avatar,
		Account:  seat.Account,
		Score:    seat.Score,
		Place:    seat.Place,
		Present:  seat.Present,
	}
}
