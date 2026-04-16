package main

import (
	"context"
	"log"
	"time"

	_ "github.com/joho/godotenv/autoload"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
	"watchemgo/workerutil"
)

// StaleQuerier abstracts the sqlc.Queries methods used by stalechecker,
// enabling unit tests with mock implementations.
type StaleQuerier interface {
	FindMarkStaleAndEnqueueAlerts(ctx context.Context, batchSize int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error)
}

func main() {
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

	for _, m := range staleMonitors {
		log.Printf("stalechecker: monitor %q (%s) marked down and alert enqueued", m.Name, m.ID)
		metrics.AlertsEnqueuedTotal.WithLabelValues("down").Inc()
	}
}
