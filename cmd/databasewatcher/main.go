package main

import (
	"context"
	"errors"
	"log/slog"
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
	rec := reconciler.New(databasementClient, logger, cfg.CredentialsFile)
	w := watcher.New(docker, rec, logger, cfg.DeleteOnStop, cfg.ReconcileInterval)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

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
	d := time.Duration(1<<uint(attempt)) * time.Second
	if d > 60*time.Second {
		d = 60 * time.Second
	}
	return d
}
