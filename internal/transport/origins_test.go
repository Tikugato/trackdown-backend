package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func probe(t *testing.T, policy Origins, method, origin string) *httptest.ResponseRecorder {
	t.Helper()
	handler := policy.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	request := httptest.NewRequest(method, "/pools", nil)
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestOriginsWideOpenByDefault(t *testing.T) {
	policy := NewOrigins("*")
	if !policy.Any() {
		t.Fatal("an unset list should allow any origin so local development works")
	}
	got := probe(t, policy, http.MethodGet, "http://localhost:5173")
	if allowed := got.Header().Get("Access-Control-Allow-Origin"); allowed != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", allowed)
	}
}

func TestOriginsEchoesOnlyWhatIsListed(t *testing.T) {
	policy := NewOrigins("https://trackdown.tikugato.dev, https://tikugato.dev/")
	if policy.Any() {
		t.Fatal("a configured list must not be treated as wide open")
	}

	allowed := probe(t, policy, http.MethodGet, "https://trackdown.tikugato.dev")
	if got := allowed.Header().Get("Access-Control-Allow-Origin"); got != "https://trackdown.tikugato.dev" {
		t.Errorf("allowed origin echoed as %q", got)
	}
	if vary := allowed.Header().Get("Vary"); vary != "Origin" {
		t.Errorf("Vary = %q, want Origin so caches do not mix responses", vary)
	}

	blocked := probe(t, policy, http.MethodGet, "https://evil.example")
	if got := blocked.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("an unlisted origin got %q, want no header at all", got)
	}

	trailing := probe(t, policy, http.MethodGet, "https://tikugato.dev")
	if got := trailing.Header().Get("Access-Control-Allow-Origin"); got != "https://tikugato.dev" {
		t.Errorf("a trailing slash in config broke matching, got %q", got)
	}
}

func TestOriginsAnswersPreflight(t *testing.T) {
	policy := NewOrigins("https://trackdown.tikugato.dev")
	got := probe(t, policy, http.MethodOptions, "https://trackdown.tikugato.dev")
	if got.Code != http.StatusNoContent {
		t.Errorf("preflight returned %d, want 204", got.Code)
	}
	if methods := got.Header().Get("Access-Control-Allow-Methods"); methods == "" {
		t.Error("preflight did not say which methods are allowed")
	}
}

func TestWebsocketAndHTTPShareOnePolicy(t *testing.T) {
	policy := NewOrigins("https://trackdown.tikugato.dev")
	patterns := policy.Patterns()
	if len(patterns) != 1 || patterns[0] != "trackdown.tikugato.dev" {
		t.Errorf("websocket patterns = %v, want the host of the one allowed origin", patterns)
	}
	if NewOrigins("*").Patterns() != nil {
		t.Error("a wide open policy should hand the websocket no patterns and skip verification instead")
	}
}
