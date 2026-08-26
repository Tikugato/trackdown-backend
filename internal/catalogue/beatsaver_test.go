package catalogue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func fakeBeatSaver(t *testing.T, known map[string]int) (*BeatSaverClient, *[]int) {
	t.Helper()
	var mu sync.Mutex
	var batchSizes []int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hashes := strings.Split(strings.TrimPrefix(r.URL.Path, "/maps/hash/"), ",")
		mu.Lock()
		batchSizes = append(batchSizes, len(hashes))
		mu.Unlock()

		found := map[string]BeatSaverMap{}
		for _, hash := range hashes {
			if duration, ok := known[hash]; ok {
				found[hash] = BeatSaverMap{ID: "bs" + hash[:4], Metadata: BeatSaverDetails{Duration: duration}}
			}
		}
		json.NewEncoder(w).Encode(found)
	}))
	t.Cleanup(server.Close)

	client := NewBeatSaverClient("test", 0)
	client.baseURL = server.URL
	return client, &batchSizes
}

func TestBeatSaverBatchesFiftyHashesPerCall(t *testing.T) {
	known := map[string]int{}
	hashes := make([]string, 0, 120)
	for i := range 120 {
		hash := fmt.Sprintf("%040x", i)
		hashes = append(hashes, strings.ToUpper(hash))
		known[hash] = 100 + i
	}

	client, batchSizes := fakeBeatSaver(t, known)
	resolved, err := client.MapsByHash(context.Background(), hashes)
	if err != nil {
		t.Fatalf("MapsByHash: %v", err)
	}
	if len(resolved) != 120 {
		t.Errorf("resolved %d maps, want 120", len(resolved))
	}
	if want := []int{50, 50, 20}; fmt.Sprint(*batchSizes) != fmt.Sprint(want) {
		t.Errorf("batch sizes %v, want %v", *batchSizes, want)
	}
	for _, size := range *batchSizes {
		if size > beatSaverBatchSize {
			t.Errorf("batch of %d exceeds the documented limit of %d", size, beatSaverBatchSize)
		}
	}
}

func TestBeatSaverLowercasesHashesAndDropsMisses(t *testing.T) {
	client, _ := fakeBeatSaver(t, map[string]int{"aaaa000000000000000000000000000000000000": 90})
	resolved, err := client.MapsByHash(context.Background(), []string{
		"AAAA000000000000000000000000000000000000",
		"BBBB000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("MapsByHash: %v", err)
	}
	if len(resolved) != 1 {
		t.Fatalf("resolved %d maps, want 1 (the unknown hash must not appear)", len(resolved))
	}
	if _, ok := resolved["aaaa000000000000000000000000000000000000"]; !ok {
		t.Errorf("resolved map is not keyed by the lowercase hash: %v", resolved)
	}
}

func TestBeatSaverRetriesAfterRateLimit(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		json.NewEncoder(w).Encode(map[string]BeatSaverMap{
			"aaaa000000000000000000000000000000000000": {ID: "x", Metadata: BeatSaverDetails{Duration: 60}},
			"bbbb000000000000000000000000000000000000": {ID: "y", Metadata: BeatSaverDetails{Duration: 70}},
		})
	}))
	t.Cleanup(server.Close)

	client := NewBeatSaverClient("test", 0)
	client.baseURL = server.URL
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resolved, err := client.MapsByHash(ctx, []string{
		"aaaa000000000000000000000000000000000000",
		"bbbb000000000000000000000000000000000000",
	})
	if err != nil {
		t.Fatalf("MapsByHash after 429: %v", err)
	}
	if len(resolved) != 2 || calls != 2 {
		t.Errorf("resolved %d maps in %d calls, want 2 in 2", len(resolved), calls)
	}
}

func splitHashes(path string) []string {
	return strings.Split(strings.TrimPrefix(path, "/maps/hash/"), ",")
}
