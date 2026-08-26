package transport

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const seenTimeout = 3 * time.Second

type Hub struct {
	registry   *lobby.Registry
	picker     lobby.Picker
	clips      *ClipSigner
	friends    FriendSource
	presence   *Presence
	daily      DailyPlayer
	leadIn     time.Duration
	emptyGrace time.Duration
	log        *slog.Logger
	origins    Origins
	identity   *identityBook
	sessions   atomic.Int64
}

func (h *Hub) Sessions() int64 {
	return h.sessions.Load()
}

func (h *Hub) Presence() *Presence {
	return h.presence
}

func (h *Hub) friendsOf(ctx context.Context, playerID string) []string {
	if h.friends == nil {
		return nil
	}
	ids, err := h.friends.FriendIDs(ctx, playerID)
	if err != nil {
		h.log.Warn("could not load friends for presence", "player", playerID, "error", err)
	}
	return ids
}

func (h *Hub) markSeen(playerID string) {
	if h.friends == nil || playerID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), seenTimeout)
	defer cancel()
	if err := h.friends.MarkSeen(ctx, playerID); err != nil {
		h.log.Warn("could not stamp last seen", "player", playerID, "error", err)
	}
}

func NewHub(registry *lobby.Registry, picker lobby.Picker, clips *ClipSigner, members Members, friends FriendSource, presence *Presence, daily DailyPlayer, leadIn, emptyGrace time.Duration, origins Origins, log *slog.Logger) *Hub {
	return &Hub{
		registry:   registry,
		picker:     picker,
		clips:      clips,
		friends:    friends,
		presence:   presence,
		daily:      daily,
		leadIn:     leadIn,
		emptyGrace: emptyGrace,
		origins:    origins,
		log:        log,
		identity:   newIdentityBook(members),
	}
}

func (h *Hub) Serve(w http.ResponseWriter, r *http.Request) {
	member := h.identity.member(r)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: h.origins.Any(),
		OriginPatterns:     h.origins.Patterns(),
	})
	if err != nil {
		h.log.Warn("websocket upgrade failed", "error", err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	h.sessions.Add(1)
	defer h.sessions.Add(-1)

	current := newSession(h, conn, member)
	defer current.close()

	go current.writeLoop(ctx)
	current.readLoop(ctx)
}
