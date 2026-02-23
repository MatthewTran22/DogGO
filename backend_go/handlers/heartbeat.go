package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
)

// HeartbeatQuerier defines the database methods used by HeartbeatHandler.
// *sqlc.Queries satisfies this interface.
type HeartbeatQuerier interface {
	RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.Monitor, error)
	GetStaleActiveMonitors(ctx context.Context) ([]sqlc.Monitor, error)
	UpdateMonitorStatus(ctx context.Context, arg sqlc.UpdateMonitorStatusParams) error
}

// HeartbeatHandler holds dependencies for the heartbeat endpoint.
type HeartbeatHandler struct {
	Queries HeartbeatQuerier
}

// Ping records a heartbeat for the monitor identified by the API key in the
// Authorization header. The header value must be "Bearer <uuid>".
// This endpoint is unauthenticated — the API key itself is the credential.
func (h *HeartbeatHandler) Ping(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := parseBearer(w, r)
	if !ok {
		return
	}

	monitor, err := h.Queries.RecordHeartbeat(r.Context(), apiKey)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("heartbeat record failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":     monitor.Status,
		"monitor_id": monitor.ID.String(),
	})
}

// parseBearer extracts a UUID from the "Authorization: Bearer <uuid>" header.
// Writes a 400 or 401 response and returns false on failure.
func parseBearer(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		http.Error(w, "missing Authorization header", http.StatusUnauthorized)
		return uuid.Nil, false
	}

	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		http.Error(w, "invalid Authorization header format", http.StatusBadRequest)
		return uuid.Nil, false
	}

	apiKey, err := uuid.Parse(strings.TrimPrefix(header, prefix))
	if err != nil {
		http.Error(w, "invalid api_key", http.StatusBadRequest)
		return uuid.Nil, false
	}

	return apiKey, true
}

// RunStaleMonitorLoop periodically checks for active monitors that have missed
// their heartbeat window and transitions them to "down". It blocks until ctx
// is cancelled.
func (h *HeartbeatHandler) RunStaleMonitorLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Use a detached context with a timeout so in-flight queries
			// finish even after the loop's ctx is cancelled during shutdown,
			// but won't block forever if Postgres hangs.
			dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
			stale, err := h.Queries.GetStaleActiveMonitors(dbCtx)
			if err != nil {
				dbCancel()
				log.Printf("stale monitor check failed: %v", err)
				continue
			}
			for _, m := range stale {
				if err := h.Queries.UpdateMonitorStatus(dbCtx, sqlc.UpdateMonitorStatusParams{
					ID:     m.ID,
					Status: "down",
					LastPingAt: pgtype.Timestamptz{
						Time:  m.LastPingAt.Time,
						Valid: m.LastPingAt.Valid,
					},
				}); err != nil {
					log.Printf("failed to mark monitor %s as down: %v", m.ID, err)
				} else {
					log.Printf("monitor %s (%s) marked as down", m.ID, m.Name)
				}
			}
			dbCancel()
		}
	}
}
