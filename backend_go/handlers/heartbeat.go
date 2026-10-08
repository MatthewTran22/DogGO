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
	"github.com/jackc/pgx/v5/pgconn"

	"watchemgo/db/sqlc"
)

const (
	recoveryHeartbeatRetryLimit     = 5
	recoveryHeartbeatRetryBaseDelay = 25 * time.Millisecond
)

// HeartbeatQuerier defines the database methods used by HeartbeatHandler.
// *sqlc.Queries satisfies this interface.
type HeartbeatQuerier interface {
	GetMonitorStatusByAPIKey(ctx context.Context, apiKey uuid.UUID) (string, error)
	RecordHeartbeat(ctx context.Context, arg sqlc.RecordHeartbeatParams) (sqlc.RecordHeartbeatRow, error)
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
	heartbeatAt := time.Now().UTC()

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

	row, err := h.recordHeartbeatWithRecoveryRetry(r.Context(), apiKey, heartbeatAt)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	var databaseErr *pgconn.PgError
	if errors.As(err, &databaseErr) && databaseErr.Code == "55000" {
		http.Error(w, "monitoring recovery in progress", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		log.Printf("heartbeat record failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// RecordHeartbeat commits transition events and recovery alerts atomically.
	writeJSON(w, http.StatusOK, map[string]string{
		"status":     row.Status,
		"monitor_id": row.ID.String(),
	})
}

// recordHeartbeatWithRecoveryRetry retries failed down-to-active heartbeats
// five times. All attempts reuse heartbeatAt to prevent timestamp drift.
func (h *HeartbeatHandler) recordHeartbeatWithRecoveryRetry(ctx context.Context, apiKey uuid.UUID, heartbeatAt time.Time) (sqlc.RecordHeartbeatRow, error) {
	params := sqlc.RecordHeartbeatParams{
		ApiKey:      apiKey,
		HeartbeatAt: heartbeatAt,
	}
	row, err := h.Queries.RecordHeartbeat(ctx, params)
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		return row, err
	}
	if ctx.Err() != nil {
		return sqlc.RecordHeartbeatRow{}, ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return sqlc.RecordHeartbeatRow{}, err
	}

	status, statusErr := h.Queries.GetMonitorStatusByAPIKey(ctx, apiKey)
	if statusErr != nil || status != sqlc.MonitorStatusDown {
		return sqlc.RecordHeartbeatRow{}, err
	}

	for retry := 1; retry <= recoveryHeartbeatRetryLimit; retry++ {
		delay := recoveryHeartbeatRetryBaseDelay << (retry - 1)
		log.Printf(
			"recovery heartbeat failed; retrying %d/%d in %s: %v",
			retry,
			recoveryHeartbeatRetryLimit,
			delay,
			err,
		)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return sqlc.RecordHeartbeatRow{}, ctx.Err()
		}

		row, err = h.Queries.RecordHeartbeat(ctx, params)
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			return row, err
		}
		if ctx.Err() != nil {
			return sqlc.RecordHeartbeatRow{}, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return sqlc.RecordHeartbeatRow{}, err
		}
	}

	return sqlc.RecordHeartbeatRow{}, err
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
