package lobby

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"

	"github.com/google/uuid"
)

const (
	codeLength   = 4
	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	codeAttempts = 64
)

var ErrNoCodeAvailable = errors.New("could not allocate a lobby code")

type Registry struct {
	mu        sync.Mutex
	byCode    map[string]*Lobby
	byID      map[string]*Lobby
	scheduler *Scheduler
	sink      Sink
	log       *slog.Logger
}

func NewRegistry(scheduler *Scheduler, sink Sink, log *slog.Logger) *Registry {
	if sink == nil {
		sink = discard{}
	}
	return &Registry{
		byCode:    map[string]*Lobby{},
		byID:      map[string]*Lobby{},
		scheduler: scheduler,
		sink:      sink,
		log:       log,
	}
}

func (r *Registry) Create(config Config, host Player) (*Lobby, error) {
	config.Settings = config.Settings.Normalized()
	if err := config.Settings.Validate(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	code, err := r.freeCode()
	if err != nil {
		return nil, err
	}
	made := newLobby(uuid.Must(uuid.NewV7()).String(), code, config, host, r.scheduler, r.sink, r.log)
	made.onClosed = func() { r.forget(made.id) }
	r.byCode[code] = made
	r.byID[made.id] = made
	return made, nil
}

func (r *Registry) freeCode() (string, error) {
	for range codeAttempts {
		code := randomCode()
		if _, taken := r.byCode[code]; !taken {
			return code, nil
		}
	}
	return "", ErrNoCodeAvailable
}

func randomCode() string {
	letters := make([]byte, codeLength)
	for i := range letters {
		letters[i] = codeAlphabet[rand.IntN(len(codeAlphabet))]
	}
	return string(letters)
}

func (r *Registry) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if found, ok := r.byID[id]; ok {
		delete(r.byID, id)
		delete(r.byCode, found.code)
	}
}

func (r *Registry) ByCode(code string) (*Lobby, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found, ok := r.byCode[code]
	return found, ok
}

func (r *Registry) ByID(id string) (*Lobby, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	found, ok := r.byID[id]
	return found, ok
}

func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.byID)
}

func (r *Registry) Remove(id string) {
	r.mu.Lock()
	found, ok := r.byID[id]
	if ok {
		delete(r.byID, id)
		delete(r.byCode, found.code)
	}
	r.mu.Unlock()
	if ok {
		found.Close()
	}
}

func (r *Registry) Shutdown() {
	for _, found := range r.drain() {
		found.Close()
	}
}

func (r *Registry) drain() []*Lobby {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]*Lobby, 0, len(r.byID))
	for id, found := range r.byID {
		all = append(all, found)
		delete(r.byID, id)
		delete(r.byCode, found.code)
	}
	return all
}

func (r *Registry) SeatedAnywhere(ctx context.Context, playerID string) bool {
	if playerID == "" {
		return false
	}
	for _, target := range r.live() {
		if target.Seated(ctx, playerID) {
			return true
		}
	}
	return false
}

func (r *Registry) live() []*Lobby {
	r.mu.Lock()
	defer r.mu.Unlock()
	all := make([]*Lobby, 0, len(r.byID))
	for _, found := range r.byID {
		all = append(all, found)
	}
	return all
}
