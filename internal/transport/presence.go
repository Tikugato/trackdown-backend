package transport

import (
	"context"
	"sync"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

type FriendSource interface {
	FriendIDs(ctx context.Context, playerID string) ([]string, error)
	MarkSeen(ctx context.Context, playerID string) error
}

type Status struct {
	Online bool   `json:"online"`
	Code   string `json:"code,omitempty"`
}

type standing struct {
	name     string
	sessions map[*session]struct{}
	friends  map[string]struct{}
	code     string
	joinable bool
}

func (s *standing) status() Status {
	if len(s.sessions) == 0 {
		return Status{}
	}
	if !s.joinable {
		return Status{Online: true}
	}
	return Status{Online: true, Code: s.code}
}

type Presence struct {
	mu   sync.Mutex
	here map[string]*standing
}

func NewPresence() *Presence {
	return &Presence{here: map[string]*standing{}}
}

func (p *Presence) arrive(s *session, player lobby.Player, friends []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stand, ok := p.here[player.ID]
	if !ok {
		stand = &standing{sessions: map[*session]struct{}{}, friends: map[string]struct{}{}}
		p.here[player.ID] = stand
	}
	stand.name = player.Name
	stand.joinable = player.FriendsCanJoin
	for _, id := range friends {
		stand.friends[id] = struct{}{}
	}
	stand.sessions[s] = struct{}{}
	if len(stand.sessions) == 1 {
		p.announce(player.ID, stand)
	}
}

func (p *Presence) depart(s *session, playerID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stand, ok := p.here[playerID]
	if !ok {
		return
	}
	delete(stand.sessions, s)
	if len(stand.sessions) == 0 {
		delete(p.here, playerID)
		p.announce(playerID, stand)
	}
}

func (p *Presence) moved(playerID, code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stand, ok := p.here[playerID]
	if !ok || stand.code == code {
		return
	}
	stand.code = code
	p.announce(playerID, stand)
}

func (p *Presence) SetJoinable(playerID string, joinable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	stand, ok := p.here[playerID]
	if !ok || stand.joinable == joinable {
		return
	}
	stand.joinable = joinable
	p.announce(playerID, stand)
}

func (p *Presence) Befriend(a, b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.link(a, b)
	p.link(b, a)
}

func (p *Presence) link(from, to string) {
	stand, ok := p.here[from]
	if !ok {
		return
	}
	stand.friends[to] = struct{}{}
	p.tell(stand, to, p.statusOf(to))
}

func (p *Presence) Unfriend(a, b string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unlink(a, b)
	p.unlink(b, a)
}

func (p *Presence) unlink(from, to string) {
	stand, ok := p.here[from]
	if !ok {
		return
	}
	delete(stand.friends, to)
	p.tell(stand, to, Status{})
}

func (p *Presence) Of(ids []string) map[string]Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	statuses := make(map[string]Status, len(ids))
	for _, id := range ids {
		statuses[id] = p.statusOf(id)
	}
	return statuses
}

func (p *Presence) statusOf(id string) Status {
	if stand, ok := p.here[id]; ok {
		return stand.status()
	}
	return Status{}
}

func (p *Presence) invite(from lobby.Player, to, code string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	sender, ok := p.here[from.ID]
	if !ok {
		return false
	}
	if _, friend := sender.friends[to]; !friend {
		return false
	}
	target, ok := p.here[to]
	if !ok {
		return false
	}
	for s := range target.sessions {
		s.send(EventInvited, InvitedData{PlayerID: from.ID, Name: from.Name, Code: code})
	}
	return true
}

func (p *Presence) announce(playerID string, stand *standing) {
	status := stand.status()
	for friendID := range stand.friends {
		if friend, ok := p.here[friendID]; ok {
			p.tell(friend, playerID, status)
		}
	}
}

func (p *Presence) tell(stand *standing, about string, status Status) {
	for s := range stand.sessions {
		s.send(EventFriendPresence, FriendPresenceData{PlayerID: about, Status: status})
	}
}
