package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	dockerclient "github.com/docker/docker/client"

	"github.com/sebastianfs82/databasewatcher/internal/client"
	"github.com/sebastianfs82/databasewatcher/internal/config"
	"github.com/sebastianfs82/databasewatcher/internal/reconciler"
	"github.com/sebastianfs82/databasewatcher/internal/watcher"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	// Adjust log level from configuration.
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		logger.Warn("unknown LOG_LEVEL, using info", "value", cfg.LogLevel)
		level = slog.LevelInfo
	}
	logger = slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	// Connect to the Docker daemon via DOCKER_HOST or the default Unix socket.
	docker, err := dockerclient.NewClientWithOpts(
		dockerclient.FromEnv,
		dockerclient.WithAPIVersionNegotiation(),
	)
	if err != nil {
		logger.Error("failed to create Docker client", "error", err)
		os.Exit(1)
	}
	defer func() { _ = docker.Close() }()

	databasementClient := client.New(cfg.DatabasementURL, cfg.DatabasementAPIKey)
	rec := reconciler.New(databasementClient, logger)
	w := watcher.New(docker, rec, logger, cfg.DeleteOnStop, cfg.ReconcileInterval)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Start a lightweight health-check HTTP server.
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthHandler(docker, databasementClient))
	healthSrv := &http.Server{
		Addr:        ":8080",
		Handler:     mux,
		ReadTimeout: 5 * time.Second,
	}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health server error", "error", err)
		}
	}()
	defer func() { _ = healthSrv.Shutdown(context.Background()) }()

	logger.Info("databasewatcher started",
		"url", cfg.DatabasementURL,
		"delete_on_stop", cfg.DeleteOnStop,
		"reconcile_interval", cfg.ReconcileInterval,
	)

	// Run with automatic reconnect on transient errors.
	for attempt := 0; ; attempt++ {
		err := w.Run(ctx)

		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			logger.Info("databasewatcher shutting down")
			return
		}

		delay := reconnectDelay(attempt)
		logger.Error("watcher error, reconnecting",
			"error", err,
			"attempt", attempt+1,
			"delay", delay,
		)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// reconnectDelay returns an exponential back-off (1s → 2s → 4s … max 60s).
func reconnectDelay(attempt int) time.Duration {
	// Check the exponent first: large shifts overflow to a zero or negative delay.
	if attempt >= 6 {
		return 60 * time.Second
	}
	return time.Duration(1<<uint(attempt)) * time.Second
}

// healthHandler returns an http.HandlerFunc that actively checks the two
// prerequisites the watcher requires:
//   - Docker daemon is reachable (socket / DOCKER_HOST mount present)
//   - Databasement API is reachable and not returning 5xx errors
//
// It responds with JSON {"docker":"ok","databasement":"ok"} and HTTP 200 when
// both checks pass, or HTTP 503 with the failing check(s) described.
func healthHandler(docker *dockerclient.Client, dbClient *client.Client) http.HandlerFunc {
	type checkResult struct {
		Docker       string `json:"docker"`
		Databasement string `json:"databasement"`
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()

		result := checkResult{Docker: "ok", Databasement: "ok"}
		healthy := true

		if _, err := docker.Ping(ctx); err != nil {
			result.Docker = err.Error()
			healthy = false
		}

		if err := dbClient.Ping(ctx); err != nil {
			result.Databasement = err.Error()
			healthy = false
		}

		w.Header().Set("Content-Type", "application/json")
		if healthy {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(result)
	}
}
