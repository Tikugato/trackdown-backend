package avatars

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyAContentHashIsAValidKey(t *testing.T) {
	good := strings.Repeat("ab", 32)
	if !ValidKey(good) {
		t.Errorf("ValidKey(%q) = false, want true", good)
	}
	refused := map[string]string{
		"traversal":      "../../../../etc/passwd",
		"separator":      strings.Repeat("a", 60) + "/abc",
		"short":          strings.Repeat("a", 63),
		"long":           strings.Repeat("a", 65),
		"uppercase hex":  strings.Repeat("AB", 32),
		"not hex at all": strings.Repeat("z", 64),
		"empty":          "",
	}
	for reason, key := range refused {
		if ValidKey(key) {
			t.Errorf("ValidKey accepted a %s key %q", reason, key)
		}
	}
}

func TestReadingAnInvalidKeyNeverTouchesDisk(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir, "test")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secret, []byte("not an avatar"), 0o644); err != nil {
		t.Fatalf("write decoy: %v", err)
	}
	if _, err := store.Read("../secret.txt"); err == nil {
		t.Error("a traversal key was served")
	}
	if _, err := store.Read("secret"); err == nil {
		t.Error("a non-hash key was served")
	}
}

func TestAMirroredAvatarReadsBackByItsKey(t *testing.T) {
	store, err := NewStore(t.TempDir(), "test")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	key := strings.Repeat("c", 64)
	body := []byte("pretend png")
	if err := store.write(key, body); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := store.Read(key)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("read back %q, want %q", got, body)
	}
}

func TestAPlayerWithoutAnAvatarIsNotFetched(t *testing.T) {
	store, err := NewStore(t.TempDir(), "test")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if _, err := store.Ingest(t.Context(), "123", ""); err != ErrNoAvatar {
		t.Errorf("Ingest with no hash = %v, want ErrNoAvatar and no request", err)
	}
	if _, err := store.Ingest(t.Context(), "", "abc"); err != ErrNoAvatar {
		t.Errorf("Ingest with no user id = %v, want ErrNoAvatar and no request", err)
	}
}
