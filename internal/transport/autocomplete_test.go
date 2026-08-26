package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func testPool(t *testing.T) *pgxpool.Pool {
	return dbtest.Pool(t, "transport")
}

func suggest(t *testing.T, deps Deps, rawQuery string) (int, []lobby.Suggestion) {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/autocomplete?"+rawQuery, nil)
	request.RemoteAddr = "203.0.113.7:5000"
	suggestHandler(deps)(recorder, request)

	body, _ := io.ReadAll(recorder.Body)
	if recorder.Code != http.StatusOK {
		return recorder.Code, nil
	}
	var suggestions []lobby.Suggestion
	if err := json.Unmarshal(body, &suggestions); err != nil {
		t.Fatalf("decode suggestions %q: %v", body, err)
	}
	return recorder.Code, suggestions
}

func suggestDeps() Deps {
	return Deps{Hub: &Hub{picker: fakePicker{}}, Log: quiet()}
}

func TestAutocompleteNeedsThreeCharactersAndAPool(t *testing.T) {
	poolID := db.NewID()
	scoped := url.Values{"q": {"bl"}, "pools": {poolID}}
	if _, found := suggest(t, suggestDeps(), scoped.Encode()); len(found) != 0 {
		t.Errorf("two characters returned %v, want nothing", found)
	}
	scoped.Set("q", "bla")
	_, found := suggest(t, suggestDeps(), scoped.Encode())
	if len(found) != 1 || found[0].Title != "bla in "+poolID {
		t.Errorf("suggestions = %+v, want the query looked up inside the named pool", found)
	}
	if status, _ := suggest(t, suggestDeps(), "q=bla"); status != http.StatusBadRequest {
		t.Errorf("no pools returned %d, want 400 so nothing outside a pool is ever suggested", status)
	}
	if status, _ := suggest(t, suggestDeps(), "q=bla&pools=not-an-id"); status != http.StatusBadRequest {
		t.Errorf("a bad pool id returned %d, want 400", status)
	}
}

func TestAutocompleteCarriesTheLobbyFilters(t *testing.T) {
	poolID := db.NewID()
	scoped := url.Values{"q": {"ghost"}, "pools": {poolID}, "filters": {`{"` + poolID + `":{"rating_min":7}}`}}
	_, found := suggest(t, suggestDeps(), scoped.Encode())
	if len(found) != 1 || found[0].Artist != "filtered" {
		t.Errorf("suggestions = %+v, want the pool filter applied", found)
	}
	scoped.Set("filters", "nope")
	if status, _ := suggest(t, suggestDeps(), scoped.Encode()); status != http.StatusBadRequest {
		t.Errorf("broken filters returned %d, want 400", status)
	}
}

func TestAutocompleteIsRateLimited(t *testing.T) {
	handler := suggestHandler(suggestDeps())
	limited := false
	for range suggestionsPer + 5 {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/autocomplete?q=gho&pools="+db.NewID(), nil)
		request.RemoteAddr = "203.0.113.7:5000"
		handler(recorder, request)
		if recorder.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Errorf("never rate limited after %d requests from one address", suggestionsPer+5)
	}
}

func seedPool(t *testing.T, pool *pgxpool.Pool, slug, name, kind string, songs int, public bool) string {
	t.Helper()
	ctx := context.Background()
	var sourceID *string
	if kind == "ranked" {
		var found string
		if err := pool.QueryRow(ctx, `SELECT id FROM source WHERE kind = 'scoresaber'`).Scan(&found); err != nil {
			t.Fatal(err)
		}
		sourceID = &found
	}
	id := db.NewID()
	_, err := pool.Exec(ctx, `
		INSERT INTO pool (id, slug, name, description, kind, source_id, song_count, is_public)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, slug, name, "a test pool", kind, sourceID, songs, public)
	if err != nil {
		t.Fatalf("seed pool %s: %v", slug, err)
	}
	return id
}

func listPools(t *testing.T, pool *pgxpool.Pool) []db.PoolInfo {
	t.Helper()
	recorder := httptest.NewRecorder()
	poolsHandler(Deps{Pool: pool, Log: quiet()})(recorder, httptest.NewRequest(http.MethodGet, "/pools", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("pools returned %d", recorder.Code)
	}
	var pools []db.PoolInfo
	body, _ := io.ReadAll(recorder.Body)
	if err := json.Unmarshal(body, &pools); err != nil {
		t.Fatalf("decode pools %q: %v", body, err)
	}
	return pools
}

func TestPoolsListsWhatALobbyCanActuallyUse(t *testing.T) {
	pool := testPool(t)
	ranked := seedPool(t, pool, "scoresaber-ranked", "ScoreSaber", "ranked", 2099, true)
	seedPool(t, pool, "curated-mix", "Curated Mix", "curated", 40, true)
	seedPool(t, pool, "someones-private", "Private", "curated", 12, false)
	seedPool(t, pool, "still-building", "Empty", "curated", 0, true)

	pools := listPools(t, pool)
	if len(pools) != 2 {
		t.Fatalf("listed %d pools, want the 2 public non-empty ones, got %+v", len(pools), pools)
	}
	if pools[0].Name != "ScoreSaber" || pools[1].Name != "Curated Mix" {
		t.Errorf("pools = %q and %q, want the biggest pool first", pools[0].Name, pools[1].Name)
	}

	var found db.PoolInfo
	for _, candidate := range pools {
		if candidate.ID == ranked {
			found = candidate
		}
	}
	if found.ID == "" {
		t.Fatal("the ranked pool is missing")
	}
	if found.Slug != "scoresaber-ranked" || found.Kind != "ranked" || found.SongCount != 2099 {
		t.Errorf("ranked pool = %+v, want the fields a lobby screen needs", found)
	}
	if found.Description == "" {
		t.Error("description is empty, the UI has nothing to show under the name")
	}
}

func TestPoolsReturnsAnEmptyArrayNotNull(t *testing.T) {
	pool := testPool(t)
	recorder := httptest.NewRecorder()
	poolsHandler(Deps{Pool: pool, Log: quiet()})(recorder, httptest.NewRequest(http.MethodGet, "/pools", nil))

	body, _ := io.ReadAll(recorder.Body)
	if strings.TrimSpace(string(body)) != "[]" {
		t.Errorf("empty pool list encoded as %q, want [] so the client can map over it", body)
	}
}

func TestLeaderboardExcludesGuestsAndThinSamples(t *testing.T) {
	pool := testPool(t)
	poolID := seedPool(t, pool, "ranked", "Ranked", "ranked", 100, true)
	ctx := context.Background()

	add := func(name string, guest bool, rounds int, rating float64) string {
		id := db.NewID()
		_, err := pool.Exec(ctx, `INSERT INTO player (id, display_name, colour, is_guest) VALUES ($1, $2, '#ff8800', $3)`, id, name, guest)
		if err != nil {
			t.Fatal(err)
		}
		if guest {
			return id
		}
		_, err = pool.Exec(ctx, `
			INSERT INTO player_pool_stat (player_id, pool_id, ranked_rounds, ranked_solved, mean_normalized_speed, rating)
			VALUES ($1, $2, $3, $3, $4, $4)`, id, poolID, rounds, rating)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	best := add("Best", false, 60, 1.40)
	add("Second", false, 40, 1.10)
	add("TooFewRounds", false, 5, 9.99)
	add("AGuest", true, 0, 0)

	board, err := db.Leaderboard(ctx, pool, poolID, 50, 0)
	if err != nil {
		t.Fatalf("Leaderboard: %v", err)
	}
	if len(board) != 2 {
		t.Fatalf("board has %d entries, want the 2 with enough rounds: %+v", len(board), board)
	}
	if board[0].PlayerID != best || board[0].Place != 1 {
		t.Errorf("top entry = %+v, want the highest rating first", board[0])
	}
	if board[0].Name != "Best" || board[0].Colour != "#ff8800" {
		t.Errorf("entry is missing display fields: %+v", board[0])
	}
	for _, entry := range board {
		if entry.Name == "AGuest" {
			t.Error("a guest reached the leaderboard")
		}
		if entry.Name == "TooFewRounds" {
			t.Errorf("a player with 5 rounds appeared despite the %d round minimum", 30)
		}
	}
}
