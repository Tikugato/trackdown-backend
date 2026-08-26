package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/trackdown")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != ":8080" || cfg.Environment != "development" || cfg.LogLevel != "info" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadRejectsMissingDatabaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("expected missing DATABASE_URL error, got %v", err)
	}
}

func TestLoadReportsEveryProblemAtOnce(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("LISTEN_ADDR", "8080")
	t.Setenv("LOG_LEVEL", "loud")
	_, err := Load()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"DATABASE_URL", "LISTEN_ADDR", "LOG_LEVEL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %s: %v", want, err)
		}
	}
}

func TestAddrValidation(t *testing.T) {
	for _, addr := range []string{":8080", "0.0.0.0:80", "localhost:65535"} {
		var l loader
		if l.addr("LISTEN_ADDR", addr); len(l.problems) > 0 {
			t.Errorf("addr(%q) rejected: %v", addr, l.problems)
		}
	}
	for _, addr := range []string{"8080", ":0", ":70000", ":http", "/tmp/sock:1"} {
		var l loader
		t.Setenv("LISTEN_ADDR", addr)
		if l.addr("LISTEN_ADDR", ":8080"); len(l.problems) == 0 {
			t.Errorf("addr(%q) accepted, want rejected", addr)
		}
	}
}

func TestLoadCatalogueDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/trackdown")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.SyncEnabled {
		t.Error("sync should default to enabled")
	}
	if cfg.IncrementalInterval != time.Hour || cfg.ReconcileInterval != 24*time.Hour {
		t.Errorf("unexpected intervals: %v, %v", cfg.IncrementalInterval, cfg.ReconcileInterval)
	}
	if cfg.UserAgent == "" {
		t.Error("upstream user agent must never be empty")
	}
}

func TestLoadRejectsBadIntervals(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/trackdown")
	t.Setenv("CATALOGUE_INCREMENTAL_INTERVAL", "0s")
	t.Setenv("CATALOGUE_SYNC_ENABLED", "sometimes")
	_, err := Load()
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"CATALOGUE_INCREMENTAL_INTERVAL", "CATALOGUE_SYNC_ENABLED"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %s: %v", want, err)
		}
	}
}

func TestPastedValuesLoseTheirStrayWhitespace(t *testing.T) {
	t.Setenv("DATABASE_URL", "  postgres://user:pass@localhost:5432/trackdown\r\n")
	t.Setenv("LOG_LEVEL", "debug\r")
	t.Setenv("AUDIO_CACHE_MAX_MB", " 8192 ")
	t.Setenv("CLIP_TOKEN_SECRET", "shhh\n")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("a value pasted out of a file should still load: %v", err)
	}
	if cfg.DatabaseURL != "postgres://user:pass@localhost:5432/trackdown" {
		t.Errorf("DatabaseURL = %q, want it trimmed", cfg.DatabaseURL)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want debug", cfg.LogLevel)
	}
	if cfg.AudioCacheMaxBytes != 8192<<20 {
		t.Errorf("AudioCacheMaxBytes = %d, want 8192 MB", cfg.AudioCacheMaxBytes)
	}
	if cfg.ClipTokenSecret != "shhh" {
		t.Errorf("ClipTokenSecret = %q, want it trimmed so the signing key is stable", cfg.ClipTokenSecret)
	}
}

func TestABadDatabaseURLSaysWhyWithoutLeakingIt(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://trackdown:se\rcret@postgres:5432/trackdown")
	_, err := Load()
	if err == nil {
		t.Fatal("expected a control character in the password to be rejected")
	}
	if !strings.Contains(err.Error(), "invalid control character") {
		t.Errorf("error = %v, want it to name the actual parse problem", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "se\rcret") {
		t.Errorf("error leaked the password: %v", err)
	}
}

func TestOsuCredentialsComeAsAPair(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/trackdown")
	t.Setenv("OSU_CLIENT_ID", "123")
	t.Setenv("OSU_CLIENT_SECRET", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OSU_CLIENT_SECRET") {
		t.Errorf("an id without a secret loaded, got %v", err)
	}
	t.Setenv("OSU_CLIENT_ID", "")
	t.Setenv("OSU_CLIENT_SECRET", "s3cret")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OSU_CLIENT_ID") {
		t.Errorf("a secret without an id loaded, got %v", err)
	}
	t.Setenv("OSU_CLIENT_ID", "123")
	cfg, err := Load()
	if err != nil || cfg.OsuClientID != "123" || cfg.OsuClientSecret != "s3cret" {
		t.Errorf("the pair did not load: %+v %v", cfg, err)
	}
}
