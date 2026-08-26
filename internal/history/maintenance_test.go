package history

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
)

func seedLobbyAndPlayer(t *testing.T, pool *pgxpool.Pool, name string, guest bool, lastSeen time.Time) (string, string) {
	t.Helper()
	ctx := context.Background()
	playerID := db.NewID()
	_, err := pool.Exec(ctx, `
		INSERT INTO player (id, display_name, is_guest, last_seen_at) VALUES ($1, $2, $3, $4)`,
		playerID, name, guest, lastSeen)
	if err != nil {
		t.Fatalf("seed player: %v", err)
	}
	lobbyID := db.NewID()
	_, err = pool.Exec(ctx, `
		INSERT INTO lobby (id, code, host_player_id, settings, status)
		VALUES ($1, $3, $2, '{"mode":"race","guess_time_ms":30000}'::jsonb, 'open')`, lobbyID, playerID, uniqueCode())
	if err != nil {
		t.Fatalf("seed lobby: %v", err)
	}
	return lobbyID, playerID
}

func TestEnsurePartitionsCoversTheMonthsAhead(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS message_209901`); err != nil {
		t.Fatal(err)
	}
	maintenance := NewMaintenance(pool, 30*24*time.Hour, quiet())
	if err := maintenance.EnsurePartitions(ctx); err != nil {
		t.Fatalf("EnsurePartitions: %v", err)
	}

	for _, table := range partitioned {
		want := monthsAhead + 1
		got := count(t, pool, `
			SELECT count(*) FROM pg_class c
			JOIN pg_inherits i ON i.inhrelid = c.oid
			JOIN pg_class parent ON parent.oid = i.inhparent
			WHERE parent.relname = $1 AND c.relname >= $2`, table, table+"_"+time.Now().Format("200601"))
		if got < want {
			t.Errorf("%s has %d partitions from this month onward, want at least %d", table, got, want)
		}
	}

	if err := maintenance.EnsurePartitions(ctx); err != nil {
		t.Errorf("running partition maintenance twice failed: %v", err)
	}
}

func TestTrimMessagesRespectsRetention(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	lobbyID, playerID := seedLobbyAndPlayer(t, pool, "Player", false, time.Now())

	if _, err := pool.Exec(ctx, `SELECT ensure_month_partition('message', (now() - interval '2 month')::date)`); err != nil {
		t.Fatalf("prepare old partition: %v", err)
	}
	old := time.Now().AddDate(0, -2, 0)
	insert := `INSERT INTO message (id, lobby_id, player_id, kind, body, char_count, sent_at) VALUES ($1, $2, $3, 'guess', $4, 5, $5)`
	if _, err := pool.Exec(ctx, insert, db.NewID(), lobbyID, playerID, "stale", old); err != nil {
		t.Fatalf("insert old message: %v", err)
	}
	if _, err := pool.Exec(ctx, insert, db.NewID(), lobbyID, playerID, "fresh", time.Now()); err != nil {
		t.Fatalf("insert fresh message: %v", err)
	}

	removed, err := NewMaintenance(pool, 30*24*time.Hour, quiet()).TrimMessages(ctx)
	if err != nil {
		t.Fatalf("TrimMessages: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed %d messages, want 1", removed)
	}
	if got := count(t, pool, `SELECT count(*) FROM message`); got != 1 {
		t.Errorf("%d messages left, want the fresh one only", got)
	}
	if got := count(t, pool, `SELECT count(*) FROM message WHERE body = 'fresh'`); got != 1 {
		t.Error("retention deleted the wrong message")
	}
}

func TestScrubGuestsClearsOldAliasesOnly(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	_, staleGuest := seedLobbyAndPlayer(t, pool, "OldNickname", true, time.Now().AddDate(0, 0, -40))
	_, freshGuest := seedLobbyAndPlayer(t, pool, "RecentNickname", true, time.Now())
	_, member := seedLobbyAndPlayer(t, pool, "RegisteredName", false, time.Now().AddDate(0, 0, -400))

	scrubbed, err := NewMaintenance(pool, 30*24*time.Hour, quiet()).ScrubGuests(ctx)
	if err != nil {
		t.Fatalf("ScrubGuests: %v", err)
	}
	if scrubbed != 1 {
		t.Errorf("scrubbed %d names, want 1", scrubbed)
	}

	names := map[string]string{}
	for id, label := range map[string]string{staleGuest: "stale guest", freshGuest: "fresh guest", member: "member"} {
		var name string
		if err := pool.QueryRow(ctx, `SELECT display_name FROM player WHERE id = $1`, id).Scan(&name); err != nil {
			t.Fatal(err)
		}
		names[label] = name
	}
	if names["stale guest"] != guestAlias {
		t.Errorf("stale guest name = %q, want %q", names["stale guest"], guestAlias)
	}
	if names["fresh guest"] != "RecentNickname" {
		t.Errorf("fresh guest name = %q, want it untouched", names["fresh guest"])
	}
	if names["member"] != "RegisteredName" {
		t.Errorf("registered player name = %q, scrubbing must never touch a real account", names["member"])
	}
}

func TestCloseOrphanedLobbiesFreesTheirCodes(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	seedLobbyAndPlayer(t, pool, "Player", false, time.Now())

	closed, err := CloseOrphanedLobbies(ctx, pool)
	if err != nil {
		t.Fatalf("CloseOrphanedLobbies: %v", err)
	}
	if closed != 1 {
		t.Errorf("closed %d lobbies, want 1", closed)
	}
	if got := count(t, pool, `SELECT count(*) FROM lobby WHERE status = 'closed' AND closed_at IS NOT NULL`); got != 1 {
		t.Error("the leftover lobby was not closed cleanly")
	}

	_, playerID := seedLobbyAndPlayer(t, pool, "Another", false, time.Now())
	if got := count(t, pool, `SELECT count(*) FROM lobby WHERE host_player_id = $1 AND status = 'open'`, playerID); got != 1 {
		t.Error("a new lobby could not take the freed code")
	}
}

func uniqueCode() string {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	letters := make([]byte, 4)
	for i := range letters {
		letters[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return string(letters)
}
