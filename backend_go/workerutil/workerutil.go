// Package workerutil provides shared scaffolding for background worker
// processes (stalechecker, alertworker) that follow the same pattern:
// connect to DB, poll on a ticker, serve metrics, handle signals.
package workerutil

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

// OnTickFunc is called on every poll interval tick.
type OnTickFunc func(ctx context.Context)

// Config describes a worker process.
type Config struct {
	// Name is used in log messages (e.g. "stalechecker", "alertworker").
	Name string

	// DefaultPollInterval is the polling interval when POLL_INTERVAL is unset.
	DefaultPollInterval time.Duration

	// DefaultMetricsPort is the metrics port when METRICS_PORT is unset.
	DefaultMetricsPort string

	// Setup is called once after the DB connection is established and
	// migrations are confirmed ready. It receives the sqlc Queries and
	// returns the function to call on each tick.
	Setup func(queries *sqlc.Queries) OnTickFunc
}

// Run executes the worker lifecycle: env validation, DB connect, metrics
// server, signal handling, and the ticker loop. It blocks until SIGINT or
// SIGTERM is received.
func Run(cfg Config) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}

	pollInterval := cfg.DefaultPollInterval
	if v := os.Getenv("POLL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			log.Fatalf("Invalid POLL_INTERVAL: %v", err)
		}
		pollInterval = d
	}

	if err := db.WaitForConnection(context.Background(), databaseURL); err != nil {
		log.Fatal(err)
	}
	pool, err := db.Connect(context.Background(), databaseURL)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}

	if err := db.WaitForReady(context.Background(), pool, 60*time.Second); err != nil {
		pool.Close()
		log.Fatalf("Database schema not ready: %v", err)
	}
	defer pool.Close()

	queries := sqlc.New(pool)
	onTick := cfg.Setup(queries)

	metricsSrv := metrics.ServeMetrics(cfg.Name, cfg.DefaultMetricsPort, ":")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	log.Printf("%s: starting with poll interval %s", cfg.Name, pollInterval)

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-sigChan:
			log.Printf("%s: shutting down", cfg.Name)
			cancel()
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = metricsSrv.Shutdown(shutdownCtx)
			shutdownCancel()
			return
		case <-ticker.C:
			onTick(ctx)
		}
	}
}
