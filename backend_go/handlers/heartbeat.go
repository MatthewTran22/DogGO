package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

const (
	recoveryHeartbeatRetryLimit     = 5
	recoveryHeartbeatRetryBaseDelay = 25 * time.Millisecond
	// Pause before the one retry of a request that never reached the database.
	unsentRetryDelay = 100 * time.Millisecond
)

// heartbeatDBTimeout bounds all database work for one heartbeat, retries
// included, well inside nginx's 10 s proxy timeout. Without it a hung
// database held a pool connection per request until every endpoint queued.
// A var so tests can shorten it.
var heartbeatDBTimeout = 3 * time.Second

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
}

// HeartbeatHandler holds dependencies for the heartbeat endpoint.
type HeartbeatHandler struct {
	Queries HeartbeatQuerier
	Pool    TxBeginner // nil-safe: if nil, service-message writes run without a transaction (tests).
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

	ctx, cancel := context.WithTimeout(r.Context(), heartbeatDBTimeout)
	defer cancel()
	row, err := h.recordHeartbeatWithRecoveryRetry(ctx, apiKey, heartbeatAt)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if db.IsUnavailable(err) {
		log.Printf("heartbeat: database unavailable: %v", err)
		writeDBUnavailable(w)
		return
	}
	if err != nil {
		log.Printf("heartbeat record failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// RecordHeartbeat commits transition events and recovery alerts atomically.
	//
	// A service-reported message is independent of those transitions: it fires on any heartbeat carrying one,
	// active→active included, since a still-healthy monitor is exactly the case where a service needs to report
	// a problem it can see but the dead-man's-switch cannot. Flooding is bounded
	// by the heartbeat rate limit at the proxy, not here.
	if svcMsg.reported() {
		h.recordServiceMessage(row.ID, svcMsg)
	}

	WriteJSON(w, http.StatusOK, map[string]string{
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
	// attempt records the heartbeat once. done means stop: success, unknown
	// key, or a cancelled/expired context.
	attempt := func() (row sqlc.RecordHeartbeatRow, err error, done bool) {
		row, err = h.recordOnce(ctx, params)
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			return row, err, true
		}
		if ctx.Err() != nil {
			return sqlc.RecordHeartbeatRow{}, ctx.Err(), true
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return sqlc.RecordHeartbeatRow{}, err, true
		}
		return sqlc.RecordHeartbeatRow{}, err, false
	}

	row, err, done := attempt()
	if done {
		return row, err
	}

	// Only a recovering (down) monitor is retried.
	status, statusErr := h.Queries.GetMonitorStatusByAPIKey(ctx, apiKey)
	if statusErr != nil || status != sqlc.MonitorStatusDown {
		return sqlc.RecordHeartbeatRow{}, err
	}

	for retry := 1; retry <= recoveryHeartbeatRetryLimit; retry++ {
		delay := recoveryHeartbeatRetryBaseDelay << (retry - 1)
		log.Printf("recovery heartbeat failed; retrying %d/%d in %s: %v", retry, recoveryHeartbeatRetryLimit, delay, err)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return sqlc.RecordHeartbeatRow{}, ctx.Err()
		}

		if row, err, done = attempt(); done {
			return row, err
		}
	}

	return sqlc.RecordHeartbeatRow{}, err
}

// recordOnce runs RecordHeartbeat, retrying once when the request provably
// never reached PostgreSQL (pgconn.SafeToRetry: e.g. a pooled connection that
// died while idle, or a refused connect). Those can't have committed, so the
// retry cannot double-apply; anything else is returned unchanged.
func (h *HeartbeatHandler) recordOnce(ctx context.Context, params sqlc.RecordHeartbeatParams) (sqlc.RecordHeartbeatRow, error) {
	row, err := h.Queries.RecordHeartbeat(ctx, params)
	if err == nil || !pgconn.SafeToRetry(err) {
		return row, err
	}
	select {
	case <-time.After(unsentRetryDelay):
	case <-ctx.Done():
		return sqlc.RecordHeartbeatRow{}, err
	}
	return h.Queries.RecordHeartbeat(ctx, params)
}

// recordServiceMessage writes the 'custom' event row and its alert as one
// transaction, so a reported message is never logged without being alerted on
// (or the reverse). Best-effort: the heartbeat already succeeded, so a failure
// is logged and counted but never propagated.
func (h *HeartbeatHandler) recordServiceMessage(monitorID uuid.UUID, svcMsg ServiceMonitorMSG) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var err error
	if h.Pool != nil {
		err = h.recordServiceMessageInTx(ctx, monitorID, svcMsg)
	} else {
		err = writeServiceMessage(ctx, h.Queries, monitorID, svcMsg)
	}
	if err != nil {
		log.Printf("ERROR heartbeat: failed to record %s event and alert for monitor %s — both rolled back: %v", sqlc.MonitorEventCustom, monitorID, err)
		metrics.MonitorEventInsertFailedTotal.WithLabelValues(sqlc.MonitorEventCustom).Inc()
		metrics.AlertsEnqueueFailedTotal.WithLabelValues(sqlc.AlertTypeCustom).Inc()
	}
}

func (h *HeartbeatHandler) recordServiceMessageInTx(ctx context.Context, monitorID uuid.UUID, svcMsg ServiceMonitorMSG) error {
	return WithTx(ctx, h.Pool, func(q *sqlc.Queries) error {
		return writeServiceMessage(ctx, q, monitorID, svcMsg)
	})
}

// writeServiceMessage inserts the 'custom' event and enqueues the 'custom'
// alert on q, which is either a transaction-bound *sqlc.Queries or a mock.
func writeServiceMessage(ctx context.Context, q HeartbeatQuerier, monitorID uuid.UUID, svcMsg ServiceMonitorMSG) error {
	msg, status := nullableText(svcMsg.Message), nullableText(svcMsg.Status)
	if err := q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID:      monitorID,
		EventType:      sqlc.MonitorEventCustom,
		ServiceMessage: msg,
		ServiceStatus:  status,
	}); err != nil {
		return err
	}
	_, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID:      monitorID,
		AlertType:      sqlc.AlertTypeCustom,
		ServiceMessage: msg,
		ServiceStatus:  status,
	})
	return err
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
