package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tikugato/trackdown-backend/internal/db"
	"github.com/tikugato/trackdown-backend/internal/dbtest"
	"github.com/tikugato/trackdown-backend/internal/lobby"
)

func testPool(t *testing.T) *pgxpool.Pool {
	return dbtest.Pool(t, "catalogue")
}

type fakeSource struct {
	beatSaber
	kind      string
	maps      *[]RankedMap
	pageSize  int
	visits    int
	failAfter int
}

func (f *fakeSource) Kind() string { return f.kind }

func (f *fakeSource) Pool() PoolSpec {
	return PoolSpec{Slug: f.kind + "-ranked", Name: f.kind + " ranked", Blurb: "a test pool"}
}

func (f *fakeSource) EachRanked(_ context.Context, newestFirst bool, visit func([]RankedMap) (bool, error)) error {
	current := slices.Clone(*f.maps)
	if newestFirst {
		slices.Reverse(current)
	}
	size := max(f.pageSize, 1)
	for start := 0; start < len(current); start += size {
		f.visits++
		keepGoing, err := visit(current[start:min(start+size, len(current))])
		if err != nil || !keepGoing {
			return err
		}
		if f.failAfter > 0 && f.visits >= f.failAfter {
			return fmt.Errorf("upstream fell over after page %d", f.visits)
		}
	}
	return nil
}

func (f *fakeSource) Rating(_ context.Context, ref MapRef) ([]Difficulty, error) {
	for _, m := range *f.maps {
		if strings.EqualFold(m.Hash, ref.Hash) {
			return m.Difficulties, nil
		}
	}
	return nil, fmt.Errorf("unknown hash %s", ref.Hash)
}

func testMap(id int) RankedMap {
	return RankedMap{
		Hash:        fmt.Sprintf("%040X", id),
		ExternalID:  strconv.Itoa(id),
		BeatSaverID: fmt.Sprintf("bs%d", id),
		Title:       fmt.Sprintf("Song %d", id),
		Artist:      fmt.Sprintf("Artist %d", id%3),
		Mapper:      fmt.Sprintf("Mapper %d", id%2),
		BPM:         180,
		Difficulties: []Difficulty{
			{Order: 7, Name: "Expert", Rating: 6.1, RankedAt: rankedOn(2026, id)},
			{Order: 9, Name: "Expert+", Rating: 8.5, RankedAt: rankedOn(2025, id)},
		},
	}
}

func testMaps(from, to int) []RankedMap {
	maps := make([]RankedMap, 0, to-from+1)
	for i := from; i <= to; i++ {
		maps = append(maps, testMap(i))
	}
	return maps
}

func stubBeatSaver(t *testing.T) *BeatSaverClient {
	t.Helper()
	beatSaver := NewBeatSaverClient("test", 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		found := map[string]BeatSaverMap{}
		hashes := splitHashes(r.URL.Path)
		for _, hash := range hashes {
			found[hash] = BeatSaverMap{
				ID:       "bs" + hash[:4],
				Metadata: BeatSaverDetails{Duration: 170, LevelAuthorName: "Fallback Mapper"},
				Versions: []BeatSaverVersion{{Hash: hash, CoverURL: "https://cdn.beatsaver.com/" + hash + ".jpg"}},
			}
		}
		if len(hashes) == 1 {
			json.NewEncoder(w).Encode(found[hashes[0]])
			return
		}
		json.NewEncoder(w).Encode(found)
	}))
	t.Cleanup(server.Close)
	beatSaver.baseURL = server.URL
	return beatSaver
}

func syncerFor(t *testing.T, pool *pgxpool.Pool, source *fakeSource) *Syncer {
	t.Helper()
	source.beatSaber = beatSaber{stubBeatSaver(t)}
	return NewSyncer(pool, source, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func scoreSaberFake(catalogue *[]RankedMap) *fakeSource {
	return &fakeSource{kind: "scoresaber", maps: catalogue, pageSize: 100}
}

func TestReconcileDetectsADelistedMap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	catalogue := testMaps(1, 5)
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))

	first, err := syncer.Reconcile(ctx)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if first.Stored != 5 || first.PoolSize != 5 || first.Delisted != 0 {
		t.Fatalf("first reconcile = %+v, want 5 stored, pool 5, none delisted", first)
	}

	delisted := catalogue[2].ExternalID
	catalogue = append(catalogue[:2], catalogue[3:]...)

	second, err := syncer.Reconcile(ctx)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if second.Delisted != 1 {
		t.Errorf("delisted %d maps, want 1", second.Delisted)
	}
	if second.PoolSize != 4 {
		t.Errorf("pool holds %d songs, want 4", second.PoolSize)
	}

	var isCurrent bool
	var hasDelistedAt bool
	err = pool.QueryRow(ctx, `SELECT is_current, delisted_at IS NOT NULL FROM song_source WHERE external_id = $1`, delisted).
		Scan(&isCurrent, &hasDelistedAt)
	if err != nil {
		t.Fatalf("the delisted song_source row must survive, not be deleted: %v", err)
	}
	if isCurrent || !hasDelistedAt {
		t.Errorf("delisted row has is_current=%v delisted_at set=%v, want false and true", isCurrent, hasDelistedAt)
	}
	if songs := count(t, pool, `SELECT count(*) FROM song`); songs != 5 {
		t.Errorf("song table holds %d rows, want 5 (a delisted map keeps its song row so old rounds still resolve)", songs)
	}
}

func TestReconcileDeduplicatesArtistsAndMappers(t *testing.T) {
	pool := testPool(t)
	catalogue := testMaps(1, 30)
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))

	if _, err := syncer.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if artists := count(t, pool, `SELECT count(*) FROM artist`); artists != 3 {
		t.Errorf("stored %d artists for 30 maps sharing 3 names, want 3", artists)
	}
	if mappers := count(t, pool, `SELECT count(*) FROM mapper`); mappers != 2 {
		t.Errorf("stored %d mappers for 30 maps sharing 2 names, want 2", mappers)
	}
}

func TestReconcileIsIdempotent(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	catalogue := testMaps(1, 10)
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))

	first, err := syncer.Reconcile(ctx)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	second, err := syncer.Reconcile(ctx)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if first.PoolSize != second.PoolSize || second.Delisted != 0 {
		t.Errorf("running the same catalogue twice changed things: %+v then %+v", first, second)
	}
	if songs := count(t, pool, `SELECT count(*) FROM song`); songs != 10 {
		t.Errorf("song table holds %d rows after two identical syncs, want 10", songs)
	}
}

func TestNamesSkipTheEmptyOnes(t *testing.T) {
	named := RankedMap{Artist: "Camellia"}
	unknown := RankedMap{}
	names := namesOf([]RankedMap{named, named, unknown}, func(m RankedMap) string { return m.Artist })
	if len(names) != 1 {
		t.Errorf("built %d artist rows, want 1 (the empty one must not create a row)", len(names))
	}
}

func TestSongRowNeedsADurationAndATitle(t *testing.T) {
	complete := RankedMap{Hash: "CCCC", ExternalID: "cccc", Title: "Ghost", Subtitle: "VIP", Duration: 200 * time.Second, BPM: 128, BeatSaverID: "bsid", CoverURL: "https://cdn/c.jpg"}
	row, ok := songRow(complete, map[string]string{}, map[string]string{})
	if !ok {
		t.Fatal("a complete map must produce a row")
	}
	if row.row.AudioHash != "cccc" || row.row.DurationMS != 200_000 || *row.row.BPM != 128 {
		t.Errorf("row = %+v, want the lowercased hash, 200000 ms and 128 bpm", row.row)
	}
	if *row.row.Subtitle != "VIP" || *row.row.BeatSaverID != "bsid" || row.coverURL != "https://cdn/c.jpg" {
		t.Errorf("subtitle, beatsaver id and cover = %v %v %q, want VIP, bsid and the cover", row.row.Subtitle, row.row.BeatSaverID, row.coverURL)
	}
	if _, ok := songRow(RankedMap{Hash: "DDDD", Title: "Lost"}, nil, nil); ok {
		t.Error("a map with no duration cannot be clipped and must be skipped")
	}
	if _, ok := songRow(RankedMap{Hash: "EEEE", Duration: time.Minute}, nil, nil); ok {
		t.Error("a map with no title cannot be guessed and must be skipped")
	}
}

func TestReconcileWritesAliasesAtIngest(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	stylized := testMap(1)
	stylized.Title = "M◇◇nlit"
	stylized.Artist = "seatrus"
	dashed := testMap(2)
	dashed.Title = "Camellia - Ghost"
	dashed.Artist = "Camellia"

	catalogue := []RankedMap{stylized, dashed}
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var aliases []string
	rows, err := pool.Query(ctx, `
		SELECT a.alias_normalized FROM song_alias a
		JOIN song s ON s.id = a.song_id WHERE s.title = $1 ORDER BY 1`, "M◇◇nlit")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		aliases = append(aliases, value)
	}
	if len(aliases) != 1 || aliases[0] != "moonlit" {
		t.Errorf("aliases for M◇◇nlit = %v, want [moonlit]", aliases)
	}

	var dashedAliases int
	err = pool.QueryRow(ctx, `
		SELECT count(*) FROM song_alias a JOIN song s ON s.id = a.song_id
		WHERE s.title = $1 AND a.alias_normalized IN ('camellia ghost', 'camellia', 'ghost')`, "Camellia - Ghost").Scan(&dashedAliases)
	if err != nil {
		t.Fatal(err)
	}
	if dashedAliases != 3 {
		t.Errorf("dash-split aliases stored = %d, want 3", dashedAliases)
	}

	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if total := count(t, pool, `SELECT count(*) FROM song_alias`); total != 4 {
		t.Errorf("alias count after two syncs = %d, want 4 (ingest must be idempotent)", total)
	}
}

func TestReconcileStoresRankedDateAndCountsBySource(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	catalogue := testMaps(1, 3)
	source := scoreSaberFake(&catalogue)
	syncer := syncerFor(t, pool, source)
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var stored, missing int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE ranked_at IS NOT NULL),
		       count(*) FILTER (WHERE ranked_at IS NULL)
		FROM song_source`).Scan(&stored, &missing)
	if err != nil {
		t.Fatal(err)
	}
	if stored != 3 || missing != 0 {
		t.Errorf("%d rows carry a ranked date and %d do not, want 3 and 0", stored, missing)
	}

	var inWindow int
	err = pool.QueryRow(ctx, `
		SELECT count(*) FROM song_source
		WHERE is_current AND ranked_at >= $1 AND ranked_at < $2`,
		time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)).Scan(&inWindow)
	if err != nil {
		t.Fatal(err)
	}
	if inWindow != 3 {
		t.Errorf("date-windowed query returned %d rows, want 3 (the earliest ranked difficulty dates the song)", inWindow)
	}

	count, err := db.CurrentSongCount(ctx, pool, source.Kind())
	if err != nil {
		t.Fatalf("CurrentSongCount: %v", err)
	}
	if count != 3 {
		t.Errorf("scoresaber song count = %d, want 3", count)
	}

	other, err := db.CurrentSongCount(ctx, pool, "beatleader")
	if err != nil {
		t.Fatalf("CurrentSongCount for an unsynced source: %v", err)
	}
	if other != 0 {
		t.Errorf("beatleader song count = %d, want 0 so readiness never reports on the wrong source", other)
	}
}

func TestReconcileStoresCoverArt(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	first := testMap(1)
	first.CoverURL = "https://cdn.scoresaber.com/covers/AAAA.png"
	second := testMap(2)
	second.CoverURL = "https://cdn.scoresaber.com/covers/BBBB.png"

	catalogue := []RankedMap{first, second}
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	if assets, covered := count(t, pool, `SELECT count(*) FROM asset WHERE kind = 'song_cover'`), count(t, pool, `SELECT count(*) FROM song WHERE cover_asset_id IS NOT NULL`); assets != 2 || covered != 2 {
		t.Errorf("%d cover assets for %d songs, want 2 and 2", assets, covered)
	}

	var url string
	err := pool.QueryRow(ctx, `
		SELECT a.source_url FROM song s JOIN asset a ON a.id = s.cover_asset_id WHERE s.title = $1`,
		first.Title).Scan(&url)
	if err != nil {
		t.Fatal(err)
	}
	if url != first.CoverURL {
		t.Errorf("cover url = %q, want the source's own cover over the BeatSaver one", url)
	}

	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if got := count(t, pool, `SELECT count(*) FROM asset`); got != 2 {
		t.Errorf("%d assets after two syncs, want ingest to stay idempotent", got)
	}
}

func TestTwoSongsMayShareOneCover(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	first := testMap(1)
	second := testMap(2)
	first.CoverURL = "https://cdn.beatsaver.com/shared.jpg"
	second.CoverURL = first.CoverURL

	catalogue := []RankedMap{first, second}
	if _, err := syncerFor(t, pool, scoreSaberFake(&catalogue)).Reconcile(ctx); err != nil {
		t.Fatalf("reconcile with a shared cover must not fail: %v", err)
	}
	if assets := count(t, pool, `SELECT count(*) FROM asset WHERE kind = 'song_cover'`); assets != 1 {
		t.Errorf("%d cover assets, want the one shared row", assets)
	}
	if covered := count(t, pool, `SELECT count(DISTINCT cover_asset_id) FROM song WHERE cover_asset_id IS NOT NULL`); covered != 1 {
		t.Errorf("songs point at %d distinct assets, want both on the same one", covered)
	}
	if songs := count(t, pool, `SELECT count(*) FROM song WHERE cover_asset_id IS NOT NULL`); songs != 2 {
		t.Errorf("%d songs carry a cover, want both", songs)
	}
}

func TestIncrementalStoresOnlyTheNewMaps(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	catalogue := testMaps(1, 250)
	source := scoreSaberFake(&catalogue)
	syncer := syncerFor(t, pool, source)
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	catalogue = append(catalogue, testMap(251))
	source.visits = 0
	result, err := syncer.Incremental(ctx)
	if err != nil {
		t.Fatalf("incremental: %v", err)
	}
	if result.Stored != 1 || result.PoolSize != 251 {
		t.Errorf("incremental = %+v, want 1 stored into a pool of 251", result)
	}
	if source.visits != 2 {
		t.Errorf("walked %d newest-first pages, want 2 (the one with the new map, then the first fully known page)", source.visits)
	}

	quiet, err := syncer.Incremental(ctx)
	if err != nil {
		t.Fatalf("second incremental: %v", err)
	}
	if quiet.Stored != 0 {
		t.Errorf("a quiet incremental stored %d maps, want none", quiet.Stored)
	}
}

func TestTwoSourcesShareOneSongRow(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	shared := testMap(7)
	scoreSaber := []RankedMap{testMap(1), shared}
	beatLeaderCopy := shared
	beatLeaderCopy.ExternalID = "bl-7"
	beatLeader := []RankedMap{beatLeaderCopy, testMap(2)}

	first := syncerFor(t, pool, scoreSaberFake(&scoreSaber))
	second := syncerFor(t, pool, &fakeSource{kind: "beatleader", maps: &beatLeader, pageSize: 100})
	if _, err := first.Reconcile(ctx); err != nil {
		t.Fatalf("scoresaber reconcile: %v", err)
	}
	if _, err := second.Reconcile(ctx); err != nil {
		t.Fatalf("beatleader reconcile: %v", err)
	}

	if songs := count(t, pool, `SELECT count(*) FROM song`); songs != 3 {
		t.Errorf("song table holds %d rows, want 3 (the shared hash is one song)", songs)
	}
	if listings := count(t, pool, `SELECT count(*) FROM song_source WHERE is_current`); listings != 4 {
		t.Errorf("%d current listings, want 4 (the shared song is listed by both sources)", listings)
	}
	if pools := count(t, pool, `SELECT count(*) FROM pool WHERE kind = 'ranked'`); pools != 2 {
		t.Errorf("%d ranked pools, want one per source", pools)
	}

	scoreSaber = scoreSaber[:1]
	if _, err := first.Reconcile(ctx); err != nil {
		t.Fatalf("scoresaber reconcile after unranking: %v", err)
	}
	var stillInBeatLeader int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pool_song ps
		JOIN pool p ON p.id = ps.pool_id
		JOIN song s ON s.id = ps.song_id
		WHERE p.slug = 'beatleader-ranked' AND s.audio_hash = $1`, strings.ToLower(shared.Hash)).Scan(&stillInBeatLeader)
	if err != nil {
		t.Fatal(err)
	}
	if stillInBeatLeader != 1 {
		t.Error("unranking a song on one service pulled it out of another service's pool")
	}
}

func TestRatingHintComesFromTheRoundsOwnSource(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	scoreSaber := testMaps(1, 5)
	accSaber := testMaps(6, 10)
	starSource := scoreSaberFake(&scoreSaber)
	complexitySource := &fakeSource{kind: "accsaber", maps: &accSaber, pageSize: 100}
	if _, err := syncerFor(t, pool, starSource).Reconcile(ctx); err != nil {
		t.Fatalf("scoresaber reconcile: %v", err)
	}
	if _, err := syncerFor(t, pool, complexitySource).Reconcile(ctx); err != nil {
		t.Fatalf("accsaber reconcile: %v", err)
	}

	var accPool string
	if err := pool.QueryRow(ctx, `SELECT id FROM pool WHERE slug = 'accsaber-ranked'`).Scan(&accPool); err != nil {
		t.Fatal(err)
	}
	picker := NewPicker(pool, []RankedSource{starSource, complexitySource}, nil)
	tracks, err := picker.Pick(ctx, []lobby.PoolPick{{ID: accPool}}, 3, "seed")
	if err != nil {
		t.Fatalf("pick: %v", err)
	}

	attached := map[string]lobby.Hint{}
	picker.Prepare(ctx, tracks, func(songID string, hint lobby.Hint) error {
		attached[songID] = hint
		return nil
	})
	for _, track := range tracks {
		if track.Source != "accsaber" || track.Rating != RatingComplexity {
			t.Errorf("track carries source %q rating %q, want accsaber and complexity", track.Source, track.Rating)
		}
		hint, ok := attached[track.SongID]
		if !ok {
			t.Errorf("no rating hint reached song %s", track.SongID)
			continue
		}
		if hint.Kind != RatingComplexity || hint.Value != "Expert: 6.10, Expert+: 8.50" {
			t.Errorf("hint = %+v, want a complexity hint with both difficulties easiest first", hint)
		}
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var found int
	if err := pool.QueryRow(context.Background(), query).Scan(&found); err != nil {
		t.Fatalf("count: %v", err)
	}
	return found
}

func TestSameSeedDrawsTheSameSongs(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	catalogue := testMaps(1, 40)
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var poolID string
	if err := pool.QueryRow(ctx, `SELECT id FROM pool LIMIT 1`).Scan(&poolID); err != nil {
		t.Fatal(err)
	}
	picker := NewPicker(pool, nil, nil)

	titles := func(tracks []lobby.Track) []string {
		var out []string
		for _, track := range tracks {
			out = append(out, track.Objective.Reveal().Title)
		}
		return out
	}

	first, err := picker.Pick(ctx, []lobby.PoolPick{{ID: poolID}}, 8, "steady")
	if err != nil {
		t.Fatalf("first draw: %v", err)
	}
	second, err := picker.Pick(ctx, []lobby.PoolPick{{ID: poolID}}, 8, "steady")
	if err != nil {
		t.Fatalf("second draw: %v", err)
	}
	other, err := picker.Pick(ctx, []lobby.PoolPick{{ID: poolID}}, 8, "different")
	if err != nil {
		t.Fatalf("third draw: %v", err)
	}

	if len(first) != 8 {
		t.Fatalf("drew %d tracks, want 8", len(first))
	}
	if fmt.Sprint(titles(first)) != fmt.Sprint(titles(second)) {
		t.Errorf("the same seed drew different songs:\n  %v\n  %v", titles(first), titles(second))
	}
	if fmt.Sprint(titles(first)) == fmt.Sprint(titles(other)) {
		t.Errorf("two seeds drew the same songs %v, so the seed is being ignored", titles(first))
	}

	seen := map[string]bool{}
	for _, track := range first {
		if seen[track.SongID] {
			t.Errorf("the same song was drawn twice in one game: %v", titles(first))
		}
		seen[track.SongID] = true
	}
}

func TestASourceRepeatingAMapStoresItOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	repeated := testMap(7)
	repeated.Title = "Second Sighting"
	catalogue := []RankedMap{testMap(7), repeated, testMap(8)}
	result, err := syncerFor(t, pool, scoreSaberFake(&catalogue)).Reconcile(ctx)
	if err != nil {
		t.Fatalf("reconcile with a repeated map: %v", err)
	}
	if result.Stored != 2 || result.Skipped != 1 {
		t.Errorf("result = %+v, want 2 stored and the repeat skipped", result)
	}
	if songs := count(t, pool, `SELECT count(*) FROM song WHERE title = 'Song 7'`); songs != 1 {
		t.Errorf("stored %d rows for the repeated map, want 1 and the first sighting kept", songs)
	}
}

func TestAWalkThatFailsHalfwayKeepsThePagesBeforeIt(t *testing.T) {
	pool := testPool(t)
	catalogue := testMaps(1, 6)
	source := &fakeSource{kind: "scoresaber", maps: &catalogue, pageSize: 2, failAfter: 2}
	syncer := syncerFor(t, pool, source)

	if _, err := syncer.Reconcile(context.Background()); err == nil {
		t.Fatal("the walk was cut short and the reconcile must say so")
	}
	if songs := count(t, pool, `SELECT count(*) FROM song`); songs != 4 {
		t.Errorf("kept %d songs after two good pages, want 4", songs)
	}
	if size := count(t, pool, `SELECT song_count FROM pool WHERE slug = scoresaber-ranked`); size != 4 {
		t.Errorf("pool shows %d songs, want 4 so it is playable while the rest arrives", size)
	}
}

func TestAWalkThatReturnsNothingDelistsNothing(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	catalogue := testMaps(1, 3)
	syncer := syncerFor(t, pool, scoreSaberFake(&catalogue))
	if _, err := syncer.Reconcile(ctx); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	catalogue = nil
	result, err := syncer.Reconcile(ctx)
	if err != nil {
		t.Fatalf("empty reconcile: %v", err)
	}
	if result.Delisted != 0 || result.Scanned != 0 {
		t.Errorf("result = %+v, want nothing delisted when the upstream answered with nothing", result)
	}
	if current := count(t, pool, `SELECT count(*) FROM song_source WHERE is_current`); current != 3 {
		t.Errorf("%d maps still current, want all 3", current)
	}
}

func TestSongRowDropsASubtitleTheTitleAlreadyCarries(t *testing.T) {
	echoed := RankedMap{Hash: "FFFF", Title: "Green Light (Freemasons Remix)", Subtitle: "Freemasons Remix", Duration: time.Minute}
	row, ok := songRow(echoed, nil, nil)
	if !ok {
		t.Fatal("a complete map must produce a row")
	}
	if row.row.Subtitle != nil {
		t.Errorf("subtitle = %q, want it dropped as a repeat of the title", *row.row.Subtitle)
	}

	distinct := RankedMap{Hash: "GGGG", Title: "Green Light", Subtitle: "Freemasons Remix", Duration: time.Minute}
	row, ok = songRow(distinct, nil, nil)
	if !ok {
		t.Fatal("a complete map must produce a row")
	}
	if row.row.Subtitle == nil || *row.row.Subtitle != "Freemasons Remix" {
		t.Errorf("subtitle = %v, want the remix kept", row.row.Subtitle)
	}
}
