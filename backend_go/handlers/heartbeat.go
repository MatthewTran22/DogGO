package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

const (
	recoveryHeartbeatRetryLimit     = 5
	recoveryHeartbeatRetryBaseDelay = 25 * time.Millisecond
)

// maxServiceFieldBytes caps each service-reported field. Matches Discord's
// 2000-character message limit, since the text is interpolated verbatim into
// a Discord message. Over-long values are truncated, not rejected — a chatty
// message should not fail an otherwise valid heartbeat.
const maxServiceFieldBytes = 2000

// ServiceMonitorMSG is the optional heartbeat body a monitored service may send
// to report a problem inside itself (e.g. "db connection pool exhausted") while
// still pinging successfully. Both fields are optional and independent: sending
// either one is enough to raise an event and an alert.
//
// WatchEmGo never inspects or validates the content of these fields — Status is
// free text, not a fixed enum. It is the service's own vocabulary ("error",
// "warning", "degraded", anything), carried through to the user unchanged.
type ServiceMonitorMSG struct {
	Message string `json:"message,omitempty"`
	Status  string `json:"status,omitempty"`
}

// reported reports whether the service sent anything worth logging and alerting
// on. Deliberately a bare != "" check with no trimming: a whitespace-only
// message is still something the service chose to send.
func (s ServiceMonitorMSG) reported() bool {
	return s.Message != "" || s.Status != ""
}

// HeartbeatQuerier defines the database methods used by HeartbeatHandler.
// *sqlc.Queries satisfies this interface.
type HeartbeatQuerier interface {
	GetMonitorStatusByAPIKey(ctx context.Context, apiKey uuid.UUID) (string, error)
	RecordHeartbeat(ctx context.Context, arg sqlc.RecordHeartbeatParams) (sqlc.RecordHeartbeatRow, error)
	InsertMonitorEvent(ctx context.Context, arg sqlc.InsertMonitorEventParams) error
	EnqueueAlert(ctx context.Context, arg sqlc.EnqueueAlertParams) (sqlc.AlertQueue, error)
	TryClaimErrorMessageSlot(ctx context.Context, monitorID uuid.UUID) (sqlc.TryClaimErrorMessageSlotRow, error)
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

	svcMsg, ok := decodeServiceMessage(w, r)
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
	if err != nil {
		log.Printf("heartbeat record failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Log the state transition to monitor_events. Best-effort: a failure here
	// must not roll back the heartbeat. The user-visible status already changed.
	switch row.PreviousStatus {
	case sqlc.MonitorStatusPending:
		h.logMonitorEvent(row.ID, sqlc.MonitorEventFirstPing, ServiceMonitorMSG{})
	case sqlc.MonitorStatusDown:
		h.logMonitorEvent(row.ID, sqlc.MonitorEventRecovery, ServiceMonitorMSG{})
	case sqlc.MonitorStatusActive, sqlc.MonitorStatusPaused:
		// No transition: active heartbeats keep status active; paused monitors
		// stay paused (RecordHeartbeat preserves both). Nothing to log.
	default:
		// Surface unexpected statuses if a new one is added without updating
		// this switch — silent miss would be worse than a noisy log line.
		log.Printf("heartbeat: unexpected previous_status %q for monitor %s — no event logged", row.PreviousStatus, row.ID)
	}

	// A service-reported message is independent of the transition switch above:
	// it fires on any heartbeat carrying one, active→active included, since a
	// still-healthy monitor is exactly the case where a service needs to report
	// a problem it can see but the dead-man's-switch cannot.
	//
	// Rate limited to one logged report per monitor per 5-minute window, so a
	// service that reports on every heartbeat doesn't flood the event log and
	// every notification channel. Suppressed reports are counted, not dropped —
	// the monitor's page shows "N similar reports since <window start>".
	if svcMsg.reported() && h.claimErrorMessageSlot(row.ID) {
		h.logMonitorEvent(row.ID, sqlc.MonitorEventCustom, svcMsg)
		h.enqueueAlert(row.ID, sqlc.AlertTypeCustom, svcMsg)
	}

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

// logMonitorEvent inserts a row into monitor_events with a short, detached
// timeout. Failures are logged but never propagated — the heartbeat already
// succeeded and the user-visible status changed; losing a log row is preferable
// to rolling back the heartbeat.
//
// svcMsg is the zero value for state transitions, which store NULL for both
// service columns; only 'custom' events carry service-reported text.
func (h *HeartbeatHandler) logMonitorEvent(monitorID uuid.UUID, eventType string, svcMsg ServiceMonitorMSG) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Queries.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID:      monitorID,
		EventType:      eventType,
		ServiceMessage: nullableText(svcMsg.Message),
		ServiceStatus:  nullableText(svcMsg.Status),
	}); err != nil {
		log.Printf("heartbeat: failed to log %s event for monitor %s: %v", eventType, monitorID, err)
		metrics.MonitorEventInsertFailedTotal.WithLabelValues(eventType).Inc()
	}
}

// enqueueAlert queues an alert for the alertworker to dispatch, using the same
// detached, best-effort semantics as logMonitorEvent. svcMsg is the zero value
// for recovery alerts; only 'custom' alerts carry service-reported text.
func (h *HeartbeatHandler) enqueueAlert(monitorID uuid.UUID, alertType string, svcMsg ServiceMonitorMSG) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := h.Queries.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID:      monitorID,
		AlertType:      alertType,
		ServiceMessage: nullableText(svcMsg.Message),
		ServiceStatus:  nullableText(svcMsg.Status),
	}); err != nil {
		log.Printf("ERROR heartbeat: failed to enqueue %s alert for monitor %s — alert lost: %v", alertType, monitorID, err)
		metrics.AlertsEnqueueFailedTotal.WithLabelValues(alertType).Inc()
	}
}

// claimErrorMessageSlot enforces the 5-minute per-monitor cooldown on
// service-reported 'custom' events/alerts, using the same detached, best-effort
// context as logMonitorEvent and enqueueAlert. It reports whether this heartbeat
// won the current window and should therefore log + alert.
//
// A false return is the normal throttled case, not an error: the query counted
// the suppressed report on the monitor row, and the monitor's page surfaces that
// count, so nothing is silently swallowed.
//
// Fail-closed on a query error: if the cooldown can't be evaluated (DB timeout,
// pool exhaustion), the report is skipped rather than logged. The alternative
// would let a struggling database turn every heartbeat into an alert, which is
// exactly the flood this rate limit exists to prevent.
func (h *HeartbeatHandler) claimErrorMessageSlot(monitorID uuid.UUID) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	claim, err := h.Queries.TryClaimErrorMessageSlot(ctx, monitorID)
	if err != nil {
		log.Printf("heartbeat: failed to claim error-message window for monitor %s — report skipped: %v", monitorID, err)
		return false
	}
	return claim.Claimed.Bool
}

// decodeServiceMessage reads the optional ServiceMonitorMSG body. The body is
// entirely optional, so an absent or empty one (io.EOF) is success with a zero
// value — only a body that was actually sent and is malformed is a 400.
// Writes an error response and returns false only in that case.
func decodeServiceMessage(w http.ResponseWriter, r *http.Request) (ServiceMonitorMSG, bool) {
	var svcMsg ServiceMonitorMSG
	if r.Body == nil {
		return svcMsg, true
	}

	// maxBodySize (1 MB, shared with the authenticated handlers) guards against
	// an unbounded read. It is deliberately far above maxServiceFieldBytes: the
	// per-field cap truncates, so only an absurd payload is rejected outright.
	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)
	if err := json.NewDecoder(r.Body).Decode(&svcMsg); err != nil {
		if errors.Is(err, io.EOF) {
			return ServiceMonitorMSG{}, true
		}
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return ServiceMonitorMSG{}, false
	}

	svcMsg.Message = truncateUTF8(svcMsg.Message, maxServiceFieldBytes)
	svcMsg.Status = truncateUTF8(svcMsg.Status, maxServiceFieldBytes)
	return svcMsg, true
}

// truncateUTF8 caps s at maxBytes without splitting a multi-byte character.
// A raw s[:maxBytes] can cut a rune in half and yield invalid UTF-8, which
// Postgres rejects outright on insert.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// nullableText maps an empty string to SQL NULL. The service columns are
// nullable so an absent field is stored as NULL rather than an empty string —
// "not reported" and "reported as empty" stay distinguishable.
func nullableText(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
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
