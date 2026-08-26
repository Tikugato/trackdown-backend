package history

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/lobby"
)

const (
	queueDepth  = 256
	writeBudget = 30 * time.Second
)

type work struct {
	name string
	run  func(ctx context.Context, tx pgx.Tx) error
}

type Recorder struct {
	pool  *pgxpool.Pool
	log   *slog.Logger
	queue chan work
	done  chan struct{}
	wg    sync.WaitGroup
	once  sync.Once
}

func NewRecorder(pool *pgxpool.Pool, log *slog.Logger) *Recorder {
	r := &Recorder{
		pool:  pool,
		log:   log,
		queue: make(chan work, queueDepth),
		done:  make(chan struct{}),
	}
	r.wg.Add(1)
	go r.drain()
	return r
}

func (r *Recorder) Stop() {
	r.once.Do(func() { close(r.done) })
	r.wg.Wait()
}

func (r *Recorder) Pending() int {
	return len(r.queue)
}

func (r *Recorder) enqueue(name string, run func(ctx context.Context, tx pgx.Tx) error) {
	select {
	case r.queue <- work{name: name, run: run}:
	default:
		r.log.Error("history queue is full, dropping a write", "write", name)
	}
}

func (r *Recorder) drain() {
	defer r.wg.Done()
	for {
		select {
		case job := <-r.queue:
			r.perform(job)
		case <-r.done:
			r.flush()
			return
		}
	}
}

func (r *Recorder) flush() {
	for {
		select {
		case job := <-r.queue:
			r.perform(job)
		default:
			return
		}
	}
}

func (r *Recorder) perform(job work) {
	ctx, cancel := context.WithTimeout(context.Background(), writeBudget)
	defer cancel()

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		r.log.ErrorContext(ctx, "history write could not begin", "write", job.name, "error", err)
		return
	}
	defer tx.Rollback(ctx)

	if err := job.run(ctx, tx); err != nil {
		r.log.ErrorContext(ctx, "history write failed", "write", job.name, "error", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		r.log.ErrorContext(ctx, "history write could not commit", "write", job.name, "error", err)
	}
}

func (r *Recorder) LobbyOpened(record lobby.LobbyRecord) {
	r.enqueue("lobby_opened", func(ctx context.Context, tx pgx.Tx) error {
		if err := writePlayers(ctx, tx, []lobby.Player{record.Host}); err != nil {
			return err
		}
		return openLobby(ctx, tx, record)
	})
}

func (r *Recorder) LobbyEvent(record lobby.LobbyEventRecord) {
	r.enqueue("lobby_event", func(ctx context.Context, tx pgx.Tx) error {
		return writeLobbyEvent(ctx, tx, record)
	})
}

func (r *Recorder) LobbyChat(record lobby.LobbyChatRecord) {
	r.enqueue("lobby_chat", func(ctx context.Context, tx pgx.Tx) error {
		return writeChat(ctx, tx, record)
	})
}

func (r *Recorder) GameStarted(record lobby.GameRecord) {
	r.enqueue("game_started", func(ctx context.Context, tx pgx.Tx) error {
		if err := writePlayers(ctx, tx, record.Players); err != nil {
			return err
		}
		if err := writeLobby(ctx, tx, record); err != nil {
			return err
		}
		return writeGame(ctx, tx, record)
	})
}

func (r *Recorder) RoundFinished(record lobby.RoundRecord) {
	r.enqueue("round_finished", func(ctx context.Context, tx pgx.Tx) error {
		if err := writeRound(ctx, tx, record); err != nil {
			return err
		}
		if err := writeResults(ctx, tx, record); err != nil {
			return err
		}
		if err := writeGuesses(ctx, tx, record); err != nil {
			return err
		}
		if err := writeHints(ctx, tx, record); err != nil {
			return err
		}
		if err := writeSkips(ctx, tx, record); err != nil {
			return err
		}
		return rollUpSong(ctx, tx, record)
	})
}

func (r *Recorder) GameFinished(summary lobby.GameSummary) {
	r.enqueue("game_finished", func(ctx context.Context, tx pgx.Tx) error {
		if err := closeGame(ctx, tx, summary); err != nil {
			return err
		}
		if err := writeGamePlayers(ctx, tx, summary); err != nil {
			return err
		}
		if err := rollUpPlayers(ctx, tx, summary); err != nil {
			return err
		}
		if summary.PlayerCount < 2 {
			return nil
		}
		return rollUpPools(ctx, tx, summary)
	})
}

func fail(step string, err error) error {
	return fmt.Errorf("%s: %w", step, err)
}
