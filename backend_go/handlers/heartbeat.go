package handlers

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/time/rate"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

const (
	heartbeatRateLimit    = 10            // max requests per minute per API key
	heartbeatBurst        = 10
	limiterTTL            = 5 * time.Minute // evict limiters idle longer than this
	limiterSweepInterval  = 1 * time.Minute // how often the sweep runs
)

// HeartbeatQuerier defines the database methods used by HeartbeatHandler.
// *sqlc.Queries satisfies this interface.
type HeartbeatQuerier interface {
	RecordHeartbeat(ctx context.Context, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error)
	EnqueueAlert(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error)
	InsertMonitorEvent(ctx context.Context, arg sqlc.InsertMonitorEventParams) error
}

// limiterEntry pairs a rate limiter with the last time it was used.
type limiterEntry struct {
	limiter  *rate.Limiter
	lastSeen atomic.Int64 // unix nano timestamp, updated on each request
}

// HeartbeatHandler holds dependencies for the heartbeat endpoint.

type HeartbeatHandler struct {
	Queries   HeartbeatQuerier
	MaxJitter time.Duration // Maximum random delay before DB write to spread thundering-herd bursts. Zero disables jitter.
	limiters  sync.Map
}

// checkLimiter returns the existing rate limiter for apiKey, or nil if none exists.
// Does not allocate — unknown keys get no limiter until validated by the DB.
func (h *HeartbeatHandler) checkLimiter(apiKey uuid.UUID) *rate.Limiter {
	v, ok := h.limiters.Load(apiKey)
	if !ok {
		return nil
	}
	entry := v.(*limiterEntry)
	entry.lastSeen.Store(time.Now().UnixNano())
	return entry.limiter
}

// touchLimiter creates or refreshes the rate limiter for a validated API key.
func (h *HeartbeatHandler) touchLimiter(apiKey uuid.UUID) {
	now := time.Now().UnixNano()
	if v, ok := h.limiters.Load(apiKey); ok {
		v.(*limiterEntry).lastSeen.Store(now)
		return
	}
	entry := &limiterEntry{
		limiter: rate.NewLimiter(rate.Every(time.Minute/heartbeatRateLimit), heartbeatBurst),
	}
	entry.lastSeen.Store(now)
	h.limiters.LoadOrStore(apiKey, entry)
}

// StartLimiterSweep launches a background goroutine that periodically evicts
// rate limiters that have been idle longer than limiterTTL. Cancel the context
// to stop the sweep (e.g. during graceful shutdown). The returned channel is
// closed when the goroutine exits.
func (h *HeartbeatHandler) StartLimiterSweep(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(limiterSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				h.sweepLimiters()
			}
		}
	}()
	return done
}

// sweepLimiters deletes limiter entries that haven't been used within limiterTTL.
func (h *HeartbeatHandler) sweepLimiters() {
	cutoff := time.Now().Add(-limiterTTL).UnixNano()
	h.limiters.Range(func(key, value any) bool {
		entry := value.(*limiterEntry)
		if entry.lastSeen.Load() < cutoff {
			h.limiters.Delete(key)
		}
		return true
	})
}

// Ping records a heartbeat for the monitor identified by the API key in the
// Authorization header. The header value must be "Bearer <uuid>".
// This endpoint is unauthenticated — the API key itself is the credential.
func (h *HeartbeatHandler) Ping(w http.ResponseWriter, r *http.Request) {
	apiKey, ok := parseBearer(w, r)
	if !ok {
		return
	}

	// Only enforce the rate limit for keys that already have a limiter (i.e.,
	// keys validated by a prior successful RecordHeartbeat). Unknown keys skip
	// this check and fall through to the DB call, which validates the key.
	// This prevents invalid/unknown UUIDs from allocating limiter entries.
	if lim := h.checkLimiter(apiKey); lim != nil && !lim.Allow() {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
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

	// Key is valid — create or refresh its rate limiter for subsequent requests.
	h.touchLimiter(apiKey)

	// Log the state transition to monitor_events. Best-effort: a failure here
	// must not roll back the heartbeat. The user-visible status already changed.
	switch row.PreviousStatus {
	case "pending":
		h.logMonitorEvent(row.ID, "first_ping")
	case "down":
		h.logMonitorEvent(row.ID, "recovery")
	}

	if row.PreviousStatus == "down" {
		enqCtx, enqCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer enqCancel()
		if _, err := h.Queries.EnqueueAlert(enqCtx, sqlc.EnqueueAlertParams{
			MonitorID: row.ID,
			AlertType: "recovery",
		}); err != nil {
			log.Printf("ERROR heartbeat: failed to enqueue recovery alert for monitor %s — alert lost: %v", row.ID, err)
			metrics.AlertsEnqueueFailedTotal.WithLabelValues("recovery").Inc()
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

