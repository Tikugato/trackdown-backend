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
