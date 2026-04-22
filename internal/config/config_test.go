package config

import (
	"os"
	"testing"
)

func TestLoad_MissingURL(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "")
	t.Setenv("DATABASEMENT_API_KEY", "somekey")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error when DATABASEMENT_URL is empty")
	}
}

func TestLoad_MissingAPIKey(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "https://example.com")
	t.Setenv("DATABASEMENT_API_KEY", "")

	_, err := Load()
	if err == nil {
		t.Fatal("expected error when DATABASEMENT_API_KEY is empty")
	}
}

func TestLoad_TrimsTrailingSlashFromURL(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "https://example.com/")
	t.Setenv("DATABASEMENT_API_KEY", "key")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DatabasementURL != "https://example.com" {
		t.Errorf("URL: got %q, want %q", cfg.DatabasementURL, "https://example.com")
	}
}

func TestLoad_Defaults(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "https://example.com")
	t.Setenv("DATABASEMENT_API_KEY", "key")
	if err := os.Unsetenv("DELETE_ON_STOP"); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv("LOG_LEVEL"); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel default: got %q, want %q", cfg.LogLevel, "info")
	}
}

func TestLoad_DeleteOnStopFalse(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "https://example.com")
	t.Setenv("DATABASEMENT_API_KEY", "key")
	t.Setenv("DELETE_ON_STOP", "false")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.DeleteOnStop {
		t.Error("DeleteOnStop: expected false")
	}
}

func TestLoad_DeleteOnStopInvalidValueUsesDefault(t *testing.T) {
	t.Setenv("DATABASEMENT_URL", "https://example.com")
	t.Setenv("DATABASEMENT_API_KEY", "key")
	t.Setenv("DELETE_ON_STOP", "notabool")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// falls back to the default (false)
	if cfg.DeleteOnStop {
		t.Error("DeleteOnStop: expected fallback to false for invalid value")
	}
}
