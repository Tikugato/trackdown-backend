package transport

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func fetchClip(t *testing.T, h *harness, url string) (int, []byte) {
	t.Helper()
	response, err := http.Get(h.server.URL + url)
	if err != nil {
		t.Fatalf("fetch clip: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, body
}

func startedRound(t *testing.T, h *harness) (*client, RoundData) {
	t.Helper()
	host := h.dial(t)
	host.hello("Host")
	host.send(TypeCreate, createData())
	host.await(EventLobby)
	host.send(TypeStart, struct{}{})
	return host, decode[RoundData](t, host.await(EventRoundStarted))
}

func TestClipURLServesAudioAndLeaksNothing(t *testing.T) {
	h := newHarness(t)
	_, started := startedRound(t, h)

	status, body := fetchClip(t, h, started.ClipURL)
	if status != http.StatusOK {
		t.Fatalf("clip returned %d, want 200", status)
	}
	if !strings.HasPrefix(string(body), "OggS") {
		t.Errorf("clip body does not look like audio: %q", body[:min(16, len(body))])
	}

	hash := fmt.Sprintf("%040x", 1)
	if strings.Contains(started.ClipURL, hash) {
		t.Error("clip url contains the audio hash")
	}
	token := strings.TrimPrefix(started.ClipURL, "/clip/")
	encoded, _, _ := strings.Cut(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("token payload is not decodable: %v", err)
	}
	for _, secret := range []string{hash, "song 1", "song-1"} {
		if strings.Contains(string(payload), secret) {
			t.Errorf("decoded token payload leaks %q: %s", secret, payload)
		}
	}
}

func TestClipURLIsRejectedWhenTamperedOrExpired(t *testing.T) {
	h := newHarness(t)
	_, started := startedRound(t, h)

	token := strings.TrimPrefix(started.ClipURL, "/clip/")
	encoded, signature, _ := strings.Cut(token, ".")

	tampered := encoded[:len(encoded)-2] + "AA" + "." + signature
	if status, _ := fetchClip(t, h, "/clip/"+tampered); status != http.StatusNotFound {
		t.Errorf("tampered token returned %d, want 404", status)
	}
	if status, _ := fetchClip(t, h, "/clip/"+encoded+".not-a-signature"); status != http.StatusNotFound {
		t.Errorf("forged signature returned %d, want 404", status)
	}
	if status, _ := fetchClip(t, h, "/clip/garbage"); status != http.StatusNotFound {
		t.Errorf("garbage token returned %d, want 404", status)
	}

	expiring, err := NewClipSigner("test-secret", -time.Second)
	if err != nil {
		t.Fatal(err)
	}
	stale := expiring.Mint(RealmLobby, "lobby", "round", "player")
	if _, err := h.clips.Verify(stale); err != ErrClipTokenExpired {
		t.Errorf("expired token verified with %v, want ErrClipTokenExpired", err)
	}
	if status, _ := fetchClip(t, h, "/clip/"+stale); status != http.StatusNotFound {
		t.Errorf("expired token returned %d, want 404", status)
	}
}

func TestClipURLStopsWorkingWhenTheRoundMovesOn(t *testing.T) {
	h := newHarness(t)
	host, first := startedRound(t, h)

	if status, _ := fetchClip(t, h, first.ClipURL); status != http.StatusOK {
		t.Fatal("the clip for the running round should be served")
	}
	host.send(TypeGuess, TextData{Text: "song 1"})
	host.await(EventRoundEnded)
	second := decode[RoundData](t, host.await(EventRoundStarted))

	if status, _ := fetchClip(t, h, first.ClipURL); status != http.StatusNotFound {
		t.Errorf("the previous round's clip url still works, want 404 once the round is over")
	}
	if status, _ := fetchClip(t, h, second.ClipURL); status != http.StatusOK {
		t.Error("the current round's clip url should be served")
	}
}

func TestClipURLIsScopedToOnePlayer(t *testing.T) {
	h := newHarness(t)
	host, started := startedRound(t, h)

	guest := h.dial(t)
	guest.hello("Guest")
	guest.send(TypeJoin, JoinData{Code: decodeCode(t, h)})
	guest.await(EventLobby)
	host.await(EventPlayerJoined)

	stranger := h.clips.Mint(RealmLobby, hostLobbyID(t, h), started.RoundID, "someone-who-never-joined")
	if status, _ := fetchClip(t, h, "/clip/"+stranger); status != http.StatusNotFound {
		t.Errorf("a token minted for a player who never joined returned %d, want 404", status)
	}
}

func hostLobbyID(t *testing.T, h *harness) string {
	t.Helper()
	found, ok := h.registry.ByCode(decodeCode(t, h))
	if !ok {
		t.Fatal("lobby vanished")
	}
	return found.ID()
}

func TestCoverStaysHiddenUntilTheHintIsSpent(t *testing.T) {
	h := newHarness(t)
	host, started := startedRound(t, h)

	early := strings.Replace(started.ClipURL, "/clip/", "/cover/", 1)
	if status, _ := fetchClip(t, h, early); status != http.StatusNotFound {
		t.Errorf("the cover was served before the hint was revealed, got %d", status)
	}

	host.send(TypeHint, HintData{Kind: "cover"})
	revealed := decode[HintEventData](t, host.await(EventHint))
	if revealed.Kind != "cover" {
		t.Fatalf("hint kind = %q, want cover", revealed.Kind)
	}
	if !strings.HasPrefix(revealed.Value, "/cover/") {
		t.Fatalf("cover hint value = %q, want an opaque url", revealed.Value)
	}
	if strings.Contains(revealed.Value, "cdn.example") {
		t.Error("the cover hint handed out the real upstream url")
	}

	status, body := fetchClip(t, h, revealed.Value)
	if status != http.StatusOK {
		t.Fatalf("cover returned %d after the hint, want 200", status)
	}
	if !strings.HasPrefix(string(body), "blurred:") {
		t.Errorf("cover body %q is not the blurred variant", body)
	}
}
