package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration read from environment variables.
type Config struct {
	// DatabasementURL is the base URL of the Databasement instance (no trailing slash).
	DatabasementURL string
	// DatabasementAPIKey is the Sanctum API token used for all API calls.
	DatabasementAPIKey string
	// DeleteOnStop controls whether database servers are deleted when their
	// container stops or dies. When false (default), servers are disabled instead
	// (backups_enabled=false) and re-enabled when the container restarts.
	DeleteOnStop bool
	// LogLevel controls verbosity: debug, info, warn, error. Defaults to info.
	LogLevel string
	// ReconcileInterval is how often a full reconciliation is run in addition to
	// event-driven reconciliation. 0 disables it. Defaults to 5 minutes.
	ReconcileInterval time.Duration
	// CredentialsFile is the path to the JSON file used to persist the username
	// cache across restarts. Defaults to /data/credentials.json.
	CredentialsFile string
}

// Load reads configuration from environment variables and validates required fields.
func Load() (*Config, error) {
	cfg := &Config{
		DatabasementURL:    strings.TrimRight(getEnv("DATABASEMENT_URL", ""), "/"),
		DatabasementAPIKey: getEnv("DATABASEMENT_API_KEY", ""),
		DeleteOnStop:       getEnvBool("DELETE_ON_STOP", false),
		LogLevel:           getEnv("LOG_LEVEL", "info"),
		ReconcileInterval:  getEnvDuration("RECONCILE_INTERVAL", 5*time.Minute),
		CredentialsFile:    getEnv("CREDENTIALS_FILE", "/data/credentials.json"),
	}

	if cfg.DatabasementURL == "" {
		return nil, fmt.Errorf("DATABASEMENT_URL environment variable is required")
	}
	if cfg.DatabasementAPIKey == "" {
		return nil, fmt.Errorf("DATABASEMENT_API_KEY environment variable is required")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}
