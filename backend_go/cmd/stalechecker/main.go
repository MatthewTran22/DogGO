package main

import (
	"context"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
	"watchemgo/workerutil"
)

// StaleQuerier abstracts the sqlc.Queries methods used by stalechecker,
// enabling unit tests with mock implementations.
type StaleQuerier interface {
	FindMarkStaleAndEnqueueAlerts(ctx context.Context, batchSize int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error)
	BatchInsertDownEvents(ctx context.Context, monitorIds []uuid.UUID) error
}

func main() {
	_ = godotenv.Load("../.env")

	workerutil.Run(workerutil.Config{
		Name:                "stalechecker",
		DefaultPollInterval: 10 * time.Second,
		DefaultMetricsPort:  "9100",
		Setup: func(queries *sqlc.Queries) workerutil.OnTickFunc {
			batchSize := int32(100)
			return func(ctx context.Context) {
				processStaleMonitors(ctx, queries, batchSize)
			}
		},
	})
}

func processStaleMonitors(ctx context.Context, queries StaleQuerier, batchSize int32) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	staleMonitors, err := queries.FindMarkStaleAndEnqueueAlerts(ctx, batchSize)
	if err != nil {
		log.Printf("stalechecker: failed to find stale monitors: %v", err)
		return
	}

	if len(staleMonitors) == 0 {
		return
	}

	log.Printf("stalechecker: found %d stale monitor(s)", len(staleMonitors))
	metrics.StaleChecksTotal.Add(float64(len(staleMonitors)))

	ids := make([]uuid.UUID, len(staleMonitors))
	for i, m := range staleMonitors {
		log.Printf("stalechecker: monitor %q (%s) marked down and alert enqueued", m.Name, m.ID)
		metrics.AlertsEnqueuedTotal.WithLabelValues(sqlc.AlertTypeDown).Inc()
		ids[i] = m.ID
	}

	// Best-effort log of the down events. Status flip and alert enqueue already
	// committed; a failure here just means the analytics page misses a row.
	// Detached context with its own short timeout so a tick deadline doesn't
	// cancel the log write — mirrors the heartbeat handler's logMonitorEvent.
	logCtx, logCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer logCancel()
	if err := queries.BatchInsertDownEvents(logCtx, ids); err != nil {
		log.Printf("stalechecker: failed to log %d down event(s): %v", len(ids), err)
		metrics.MonitorEventInsertFailedTotal.WithLabelValues(sqlc.MonitorEventDown).Add(float64(len(ids)))
	}
}
