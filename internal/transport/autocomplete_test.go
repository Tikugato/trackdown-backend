package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
)

func testPool(t *testing.T) *pgxpool.Pool {
	return dbtest.Pool(t, "transport")
}

func seedSong(t *testing.T, pool *pgxpool.Pool, title string, aliases ...string) {
	t.Helper()
	ctx := context.Background()
	artistID := db.NewID()
	songID := db.NewID()
	_, err := pool.Exec(ctx, `INSERT INTO artist (id, name, name_normalized) VALUES ($1, $2, $3)`, artistID, "Camellia", "camellia-"+songID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO song (id, audio_hash, title, artist_id, duration_ms)
		VALUES ($1, $2, $3, $4, 180000)`, songID, songID, title, artistID)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range aliases {
		_, err := pool.Exec(ctx, `
			INSERT INTO song_alias (id, song_id, alias_normalized, source) VALUES ($1, $2, $3, 'title')`,
			db.NewID(), songID, alias)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func suggest(t *testing.T, suggester *Suggester, query string) (int, []db.Suggestion) {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/autocomplete?q="+query, nil)
	request.RemoteAddr = "203.0.113.7:5000"
	suggester.Handle(recorder, request)

	body, _ := io.ReadAll(recorder.Body)
	if recorder.Code != http.StatusOK {
		return recorder.Code, nil
	}
	var suggestions []db.Suggestion
	if err := json.Unmarshal(body, &suggestions); err != nil {
		t.Fatalf("decode suggestions %q: %v", body, err)
	}
	return recorder.Code, suggestions
}

func titlesOf(suggestions []db.Suggestion) []string {
	titles := make([]string, 0, len(suggestions))
	for _, found := range suggestions {
		titles = append(titles, found.Title)
	}
	return titles
}

func TestAutocompleteNeedsThreeCharactersAndMatchesAliases(t *testing.T) {
	pool := testPool(t)
	seedSong(t, pool, "Blackmagik Blazing", "blackmagik blazing")
	seedSong(t, pool, "Black Rover", "black rover")
	seedSong(t, pool, "Ghost", "ghost")

	if _, titles := suggest(t, NewSuggester(pool), "bl"); len(titles) != 0 {
		t.Errorf("two characters returned %v, want nothing", titles)
	}

	_, found := suggest(t, NewSuggester(pool), "bla")
	titles := titlesOf(found)
	if len(titles) != 2 {
		t.Fatalf("three characters returned %v, want both Black titles", titles)
	}
	if titles[0] != "Black Rover" || titles[1] != "Blackmagik Blazing" {
		t.Errorf("suggestions = %v, want them sorted by title", titles)
	}

	_, exact := suggest(t, NewSuggester(pool), "ghost")
	if len(exact) != 1 || exact[0].Title != "Ghost" {
		t.Errorf("suggestions = %v, want just Ghost", exact)
	}

	_, none := suggest(t, NewSuggester(pool), "zzzz")
	if len(none) != 0 {
		t.Errorf("suggestions = %v, want nothing", none)
	}
}

func TestAutocompleteIsRateLimited(t *testing.T) {
	pool := testPool(t)
	seedSong(t, pool, "Ghost", "ghost")
	suggester := NewSuggester(pool)

	limited := false
	for range suggestionsPer + 5 {
		if status, _ := suggest(t, suggester, "gho"); status == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Errorf("never rate limited after %d requests from one address", suggestionsPer+5)
	}
}

func TestAutocompleteNeverReturnsTheWholeLibrary(t *testing.T) {
	pool := testPool(t)
	for i := range maxSuggestions + 15 {
		title := "Song Number " + string(rune('A'+i))
		seedSong(t, pool, title, "song number "+string(rune('a'+i)))
	}
	_, titles := suggest(t, NewSuggester(pool), "song")
	if len(titles) > maxSuggestions {
		t.Errorf("returned %d suggestions, want at most %d", len(titles), maxSuggestions)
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
	ranked := seedPool(t, pool, "scoresaber-ranked", "ScoreSaber Ranked", "ranked", 2099, true)
	seedPool(t, pool, "curated-mix", "Curated Mix", "curated", 40, true)
	seedPool(t, pool, "someones-private", "Private", "curated", 12, false)
	seedPool(t, pool, "still-building", "Empty", "curated", 0, true)

	pools := listPools(t, pool)
	if len(pools) != 2 {
		t.Fatalf("listed %d pools, want the 2 public non-empty ones, got %+v", len(pools), pools)
	}
	if pools[0].Name != "ScoreSaber Ranked" || pools[1].Name != "Curated Mix" {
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

func seedSongByArtist(t *testing.T, pool *pgxpool.Pool, title, artist, artistNormalized string) {
	t.Helper()
	ctx := context.Background()
	songID := db.NewID()
	var artistID string
	err := pool.QueryRow(ctx, `
		INSERT INTO artist (id, name, name_normalized) VALUES ($1, $2, $3)
		ON CONFLICT (name_normalized) DO UPDATE SET name = EXCLUDED.name
		RETURNING id`, db.NewID(), artist, artistNormalized).Scan(&artistID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO song (id, audio_hash, title, artist_id, duration_ms)
		VALUES ($1, $2, $3, $4, 180000)`, songID, songID, title, artistID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO song_alias (id, song_id, alias_normalized, source) VALUES ($1, $2, $3, 'title')`,
		db.NewID(), songID, strings.ToLower(title))
	if err != nil {
		t.Fatal(err)
	}
}

func TestTypingAnArtistSuggestsTheirTitles(t *testing.T) {
	pool := testPool(t)
	seedSongByArtist(t, pool, "Big Daddy", "USAO", "usao")
	seedSongByArtist(t, pool, "Chariot", "USAO", "usao")
	seedSongByArtist(t, pool, "Ghost", "Camellia", "camellia")

	_, found := suggest(t, NewSuggester(pool), "usao")
	titles := titlesOf(found)
	if len(titles) != 2 {
		t.Fatalf("suggestions for an artist = %v, want both of their titles", titles)
	}
	for _, wanted := range []string{"Big Daddy", "Chariot"} {
		if !slices.Contains(titles, wanted) {
			t.Errorf("suggestions %v are missing %q", titles, wanted)
		}
	}
	if slices.Contains(titles, "Ghost") {
		t.Error("a different artist's title showed up")
	}
}

func TestATitleMatchOutranksAnArtistMatch(t *testing.T) {
	pool := testPool(t)
	seedSongByArtist(t, pool, "Zebra", "Nekomata", "nekomata")
	seedSongByArtist(t, pool, "Nekomata Anthem", "Someone Else", "someone else")

	_, found := suggest(t, NewSuggester(pool), "nekomata")
	if len(found) != 2 {
		t.Fatalf("suggestions = %+v, want the title match and the artist match", found)
	}
	if found[0].Title != "Nekomata Anthem" {
		t.Errorf("first suggestion = %+v, want the title match ahead of the artist match", found[0])
	}
}

func TestSuggestionsMatchAnywhereAndCarryTheArtist(t *testing.T) {
	pool := testPool(t)
	seedSongByArtist(t, pool, "I'll Be Fine", "Rameses B", "rameses b")
	seedSongByArtist(t, pool, "Fine Line", "Camellia", "camellia")
	seedSongByArtist(t, pool, "Ghost", "Camellia", "camellia")

	_, found := suggest(t, NewSuggester(pool), "fine")
	if len(found) != 2 {
		t.Fatalf("suggestions = %+v, want both titles containing fine", found)
	}
	if found[0].Title != "Fine Line" || found[0].Artist != "Camellia" {
		t.Errorf("first suggestion = %+v, want the title starting with the query and its artist", found[0])
	}
	if found[1].Title != "I'll Be Fine" || found[1].Artist != "Rameses B" {
		t.Errorf("second suggestion = %+v, want the title containing the query later and its artist", found[1])
	}
}
