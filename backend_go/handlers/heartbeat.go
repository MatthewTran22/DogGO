package handlers

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

// HeartbeatQuerier defines the database methods used by HeartbeatHandler.
// *sqlc.Queries satisfies this interface.
type HeartbeatQuerier interface {
	RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error)
	EnqueueAlert(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error)
	InsertMonitorEvent(ctx context.Context, arg sqlc.InsertMonitorEventParams) error
}

// HeartbeatHandler holds dependencies for the heartbeat endpoint.
type HeartbeatHandler struct {
	Queries   HeartbeatQuerier
	MaxJitter time.Duration // Maximum random delay before DB write to spread thundering-herd bursts. Zero disables jitter.
}

// Ping records a heartbeat for the monitor identified by the API key in the
// Authorization header. The header value must be "Bearer <uuid>".
// This endpoint is unauthenticated — the API key itself is the credential.
func (h *HeartbeatHandler) Ping(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := parseBearer(w, r)
	if !ok {
		return
	}

	// Spread concurrent DB writes by sleeping a random duration in [0, MaxJitter).
	// Monitors fired by cron at the same second get staggered across the jitter window.
	if h.MaxJitter > 0 {
		jitter := time.Duration(rand.Int64N(int64(h.MaxJitter)))
		select {
		case <-time.After(jitter):
		case <-r.Context().Done():
			return
		}
	}

	row, err := h.Queries.RecordHeartbeat(r.Context(), apiKey)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("heartbeat record failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Log the state transition to monitor_events. Best-effort: a failure here
	// must not roll back the heartbeat. The user-visible status already changed.
	switch row.PreviousStatus {
	case sqlc.MonitorStatusPending:
		h.logMonitorEvent(row.ID, sqlc.MonitorEventFirstPing)
	case sqlc.MonitorStatusDown:
		h.logMonitorEvent(row.ID, sqlc.MonitorEventRecovery)
	case sqlc.MonitorStatusActive, sqlc.MonitorStatusPaused:
		// No transition: active heartbeats keep status active; paused monitors
		// stay paused (RecordHeartbeat preserves both). Nothing to log.
	default:
		// Surface unexpected statuses if a new one is added without updating
		// this switch — silent miss would be worse than a noisy log line.
		log.Printf("heartbeat: unexpected previous_status %q for monitor %s — no event logged", row.PreviousStatus, row.ID)
	}

	if row.PreviousStatus == sqlc.MonitorStatusDown {
		enqCtx, enqCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer enqCancel()
		if _, err := h.Queries.EnqueueAlert(enqCtx, sqlc.EnqueueAlertParams{
			MonitorID: row.ID,
			AlertType: sqlc.AlertTypeRecovery,
		}); err != nil {
			log.Printf("ERROR heartbeat: failed to enqueue recovery alert for monitor %s — alert lost: %v", row.ID, err)
			metrics.AlertsEnqueueFailedTotal.WithLabelValues(sqlc.AlertTypeRecovery).Inc()
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":     row.Status,
		"monitor_id": row.ID.String(),
	})
}

// logMonitorEvent inserts a state-transition row into monitor_events with a
// short, detached timeout. Failures are logged but never propagated — the
// heartbeat already succeeded and the user-visible status changed; losing a
// log row is preferable to rolling back the heartbeat.
func (h *HeartbeatHandler) logMonitorEvent(monitorID uuid.UUID, eventType string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Queries.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID: monitorID,
		EventType: eventType,
	}); err != nil {
		log.Printf("heartbeat: failed to log %s event for monitor %s: %v", eventType, monitorID, err)
		metrics.MonitorEventInsertFailedTotal.WithLabelValues(eventType).Inc()
	}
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

