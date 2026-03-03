package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

// TxBeginner abstracts transaction creation. *pgxpool.Pool satisfies this.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Querier defines the database methods used by ServerHandler.
// *sqlc.Queries satisfies this interface.
type Querier interface {
	CheckMonitorLimit(ctx context.Context, userID uuid.UUID) (sqlc.CheckMonitorLimitRow, error)
	GetMonitorUsage(ctx context.Context, userID uuid.UUID) (sqlc.GetMonitorUsageRow, error)
	CreateMonitor(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.Monitor, error)
	ListMonitorsByUserIDByCreated(ctx context.Context, arg sqlc.ListMonitorsByUserIDByCreatedParams) ([]sqlc.ListMonitorsByUserIDByCreatedRow, error)
	ListMonitorsByUserIDByName(ctx context.Context, arg sqlc.ListMonitorsByUserIDByNameParams) ([]sqlc.ListMonitorsByUserIDByNameRow, error)
	ListMonitorsByUserIDByStatus(ctx context.Context, arg sqlc.ListMonitorsByUserIDByStatusParams) ([]sqlc.ListMonitorsByUserIDByStatusRow, error)
	GetMonitor(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.Monitor, error)
	UpdateMonitor(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.Monitor, error)
	DeleteMonitor(ctx context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error)
	RotateAPIKey(ctx context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error)
}

// ServerHandler holds dependencies for server management endpoints.
type ServerHandler struct {
	Queries Querier
	Timers  *StaleTimerManager // nil-safe: if nil, no timers are managed.
	Pool    TxBeginner         // nil-safe: if nil, Create runs without a transaction (tests).
}

// monitorResponse is the public representation of a monitor.
// api_key is deliberately omitted — it's only returned on Create and Rotate.
type monitorResponse struct {
	ID          uuid.UUID  `json:"id"`
	UserID      uuid.UUID  `json:"user_id"`
	Name        string     `json:"name"`
	IntervalSec int32      `json:"interval_sec"`
	GracePeriod int32      `json:"grace_period"`
	Status      string     `json:"status"`
	LastPingAt  *time.Time `json:"last_ping_at"`
	CreatedAt   time.Time  `json:"created_at"`
	NotifyEmail bool       `json:"notify_email"`
}

func toMonitorResponse(m sqlc.Monitor) monitorResponse {
	var lastPing *time.Time
	if m.LastPingAt.Valid {
		lastPing = &m.LastPingAt.Time
	}
	return monitorResponse{
		ID:          m.ID,
		UserID:      m.UserID,
		Name:        m.Name,
		IntervalSec: m.IntervalSec,
		GracePeriod: m.GracePeriod,
		Status:      m.Status,
		LastPingAt:  lastPing,
		CreatedAt:   m.CreatedAt,
		NotifyEmail: m.NotifyEmail,
	}
}

// listRow holds the fields common to all ListMonitorsByUserIDBy* row types.
type listRow struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	Name        string
	IntervalSec int32
	GracePeriod int32
	Status      string
	LastPingAt  pgtype.Timestamptz
	CreatedAt   time.Time
	NotifyEmail bool
	TotalCount  int64
}

func listRowToResponse(r listRow) monitorResponse {
	var lastPing *time.Time
	if r.LastPingAt.Valid {
		lastPing = &r.LastPingAt.Time
	}
	return monitorResponse{
		ID:          r.ID,
		UserID:      r.UserID,
		Name:        r.Name,
		IntervalSec: r.IntervalSec,
		GracePeriod: r.GracePeriod,
		Status:      r.Status,
		LastPingAt:  lastPing,
		CreatedAt:   r.CreatedAt,
		NotifyEmail: r.NotifyEmail,
	}
}

func listRowsToResponses(rows []listRow) []monitorResponse {
	out := make([]monitorResponse, len(rows))
	for i, r := range rows {
		out[i] = listRowToResponse(r)
	}
	return out
}

// validSorts defines the allowed ?sort= values. Invalid values default to "created".
var validSorts = map[string]bool{
	"created": true,
	"name":    true,
	"status":  true,
}

// escapeILIKE escapes ILIKE metacharacters (%, _, \) so user input is treated
// as literal text when passed to a SQL ILIKE clause.
func escapeILIKE(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// listMonitors dispatches to the correct sort query and normalises the result
// into a uniform []listRow. Returns the rows and an error.
func (h *ServerHandler) listMonitors(ctx context.Context, uid uuid.UUID, sort, search string, limit, offset int32) ([]listRow, error) {
	switch sort {
	case "name":
		rows, err := h.Queries.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{
			UserID: uid, Limit: limit, Offset: offset, Search: search,
		})
		if err != nil {
			return nil, err
		}
		out := make([]listRow, len(rows))
		for i, r := range rows {
			out[i] = listRow{
				ID:          r.ID,
				UserID:      r.UserID,
				Name:        r.Name,
				IntervalSec: r.IntervalSec,
				GracePeriod: r.GracePeriod,
				Status:      r.Status,
				LastPingAt:  r.LastPingAt,
				CreatedAt:   r.CreatedAt,
				NotifyEmail: r.NotifyEmail,
				TotalCount:  r.TotalCount,
			}
		}
		return out, nil

	case "status":
		rows, err := h.Queries.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{
			UserID: uid, Limit: limit, Offset: offset, Search: search,
		})
		if err != nil {
			return nil, err
		}
		out := make([]listRow, len(rows))
		for i, r := range rows {
			out[i] = listRow{
				ID:          r.ID,
				UserID:      r.UserID,
				Name:        r.Name,
				IntervalSec: r.IntervalSec,
				GracePeriod: r.GracePeriod,
				Status:      r.Status,
				LastPingAt:  r.LastPingAt,
				CreatedAt:   r.CreatedAt,
				NotifyEmail: r.NotifyEmail,
				TotalCount:  r.TotalCount,
			}
		}
		return out, nil

	default: // "created"
		rows, err := h.Queries.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
			UserID: uid, Limit: limit, Offset: offset, Search: search,
		})
		if err != nil {
			return nil, err
		}
		out := make([]listRow, len(rows))
		for i, r := range rows {
			out[i] = listRow{
				ID:          r.ID,
				UserID:      r.UserID,
				Name:        r.Name,
				IntervalSec: r.IntervalSec,
				GracePeriod: r.GracePeriod,
				Status:      r.Status,
				LastPingAt:  r.LastPingAt,
				CreatedAt:   r.CreatedAt,
				NotifyEmail: r.NotifyEmail,
				TotalCount:  r.TotalCount,
			}
		}
		return out, nil
	}
}

type serverRequest struct {
	Name           string   `json:"name"`
	IntervalSec    int32    `json:"interval_sec"`
	GracePeriod    int32    `json:"grace_period"`
	NotifyChannels []string `json:"notify_channels"`
}

// notifyEmail returns true if "email" is in NotifyChannels.
func (req *serverRequest) notifyEmail() bool {
	for _, ch := range req.NotifyChannels {
		if ch == "email" {
			return true
		}
	}
	return false
}

// validate returns an error message if the request is invalid, or "" if valid.
// maxNameLen is the maximum allowed length for a server name.
const maxNameLen = 255

func (req *serverRequest) validate() string {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return "name is required"
	}
	if len(req.Name) > maxNameLen {
		return "name must be 255 characters or fewer"
	}
	if req.IntervalSec <= 0 {
		return "interval_sec must be positive"
	}
	if req.GracePeriod <= 0 {
		return "grace_period must be positive"
	}
	return ""
}

// userID extracts and parses the DB UUID from the session user in context.
// Returns 401 "not authenticated" if middleware didn't inject a user, or
// "invalid session" if the user_id can't be parsed as a UUID.
func userID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return uuid.Nil, false
	}
	id, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid session", http.StatusUnauthorized)
		return uuid.Nil, false
	}
	return id, true
}

// monitorID extracts and parses the {id} path parameter.
// Writes a 400 response and returns false if the ID is not a valid UUID.
func monitorID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid monitor ID", http.StatusBadRequest)
		return uuid.Nil, false
	}
	return id, true
}

// maxBodySize is the maximum allowed request body size (1 MB).
const maxBodySize = 1 << 20

// decodeAndValidate reads a JSON request body (with size limit) into a
// serverRequest and validates it. Returns false if it wrote an error response.
func decodeAndValidate(w http.ResponseWriter, r *http.Request) (serverRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)
	var req serverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return req, false
	}
	if msg := req.validate(); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return req, false
	}
	return req, true
}

// perPage is the number of monitors returned per page.
const perPage = 5

// writeJSON encodes v as JSON and writes it with the given status code.
// Logs an error if encoding fails (status code can't be changed at that point).
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("failed to encode response: %v", err)
	}
}

func (h *ServerHandler) Create(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	req, ok := decodeAndValidate(w, r)
	if !ok {
		return
	}

	var (
		monitor  sqlc.Monitor
		limitHit bool
		err      error
	)
	if h.Pool != nil {
		monitor, limitHit, err = h.createInTx(r.Context(), uid, req)
	} else {
		monitor, limitHit, err = h.createMonitor(r.Context(), h.Queries, uid, req)
	}

	if err != nil {
		log.Printf("failed to create monitor: %v", err)
		http.Error(w, "failed to create monitor", http.StatusInternalServerError)
		return
	}
	if limitHit {
		http.Error(w, "monitor limit reached", http.StatusForbidden)
		return
	}

	writeJSON(w, http.StatusCreated, monitor)
}

// createInTx wraps the limit check and monitor insert in a single transaction.
// The FOR UPDATE on the user row serializes concurrent creates for the same user.
func (h *ServerHandler) createInTx(ctx context.Context, uid uuid.UUID, req serverRequest) (sqlc.Monitor, bool, error) {
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return sqlc.Monitor{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	monitor, limitHit, err := h.createMonitor(ctx, sqlc.New(tx), uid, req)
	if err != nil || limitHit {
		return monitor, limitHit, err
	}

	if err := tx.Commit(ctx); err != nil {
		return sqlc.Monitor{}, false, err
	}
	return monitor, false, nil
}

// createMonitor checks the monitor limit and inserts a new monitor.
// It works with any Querier (real *sqlc.Queries or a mock).
func (h *ServerHandler) createMonitor(ctx context.Context, q Querier, uid uuid.UUID, req serverRequest) (sqlc.Monitor, bool, error) {
	limit, err := q.CheckMonitorLimit(ctx, uid)
	if err != nil {
		return sqlc.Monitor{}, false, err
	}
	if limit.MonitorLimit.Valid && limit.MonitorCount >= limit.MonitorLimit.Int32 {
		return sqlc.Monitor{}, true, nil
	}

	monitor, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID:      uid,
		Name:        req.Name,
		IntervalSec: req.IntervalSec,
		GracePeriod: req.GracePeriod,
		NotifyEmail: req.notifyEmail(),
	})
	if err != nil {
		return sqlc.Monitor{}, false, err
	}
	return monitor, false, nil
}

// listResponse wraps the monitor list with pagination and usage metadata.
type listResponse struct {
	Servers      []monitorResponse `json:"servers"`
	Total        int64             `json:"total"`
	Page         int               `json:"page"`
	PerPage      int               `json:"per_page"`
	MonitorCount int32             `json:"monitor_count"`
	MonitorLimit *int32            `json:"monitor_limit"` // nil = unlimited
}

func (h *ServerHandler) List(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	page := 1
	if p := r.URL.Query().Get("page"); p != "" {
		if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 {
			page = parsed
		}
	}
	offset := int32((page - 1) * perPage)

	sort := r.URL.Query().Get("sort")
	if !validSorts[sort] {
		sort = "created"
	}

	search := escapeILIKE(strings.TrimSpace(r.URL.Query().Get("search")))

	rows, err := h.listMonitors(r.Context(), uid, sort, search, perPage, offset)
	if err != nil {
		http.Error(w, "failed to list monitors", http.StatusInternalServerError)
		return
	}

	var total int64
	if len(rows) > 0 {
		total = rows[0].TotalCount
	}

	usage, err := h.Queries.GetMonitorUsage(r.Context(), uid)
	if err != nil {
		log.Printf("failed to get monitor usage: %v", err)
		http.Error(w, "failed to list monitors", http.StatusInternalServerError)
		return
	}

	var monitorLimit *int32
	if usage.MonitorLimit.Valid {
		monitorLimit = &usage.MonitorLimit.Int32
	}

	writeJSON(w, http.StatusOK, listResponse{
		Servers:      listRowsToResponses(rows),
		Total:        total,
		Page:         page,
		PerPage:      perPage,
		MonitorCount: usage.MonitorCount,
		MonitorLimit: monitorLimit,
	})
}

func (h *ServerHandler) Get(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := monitorID(w, r)
	if !ok {
		return
	}

	// GetMonitor has AND user_id = $2 — ownership enforced at query level.
	monitor, err := h.Queries.GetMonitor(r.Context(), sqlc.GetMonitorParams{
		ID:     mid,
		UserID: uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to get monitor", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, toMonitorResponse(monitor))
}

func (h *ServerHandler) Update(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := monitorID(w, r)
	if !ok {
		return
	}

	req, ok := decodeAndValidate(w, r)
	if !ok {
		return
	}

	// UpdateMonitor has AND user_id = $6 — ownership enforced at query level.
	monitor, err := h.Queries.UpdateMonitor(r.Context(), sqlc.UpdateMonitorParams{
		ID:          mid,
		Name:        req.Name,
		IntervalSec: req.IntervalSec,
		GracePeriod: req.GracePeriod,
		NotifyEmail: req.notifyEmail(),
		UserID:      uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to update monitor", http.StatusInternalServerError)
		return
	}

	if h.Timers != nil && monitor.Status == "active" {
		h.Timers.ScheduleFromMonitor(monitor)
	}

	writeJSON(w, http.StatusOK, toMonitorResponse(monitor))
}

func (h *ServerHandler) Delete(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := monitorID(w, r)
	if !ok {
		return
	}

	// DeleteMonitor has AND user_id = $2 — ownership enforced at query level.
	result, err := h.Queries.DeleteMonitor(r.Context(), sqlc.DeleteMonitorParams{
		ID:     mid,
		UserID: uid,
	})
	if err != nil {
		http.Error(w, "failed to delete monitor", http.StatusInternalServerError)
		return
	}
	if result.RowsAffected() == 0 {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}

	if h.Timers != nil {
		h.Timers.Cancel(mid)
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *ServerHandler) RotateKey(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := monitorID(w, r)
	if !ok {
		return
	}

	// RotateAPIKey has AND user_id = $2 — ownership enforced at query level.
	apiKey, err := h.Queries.RotateAPIKey(r.Context(), sqlc.RotateAPIKeyParams{
		ID:     mid,
		UserID: uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to rotate API key", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"api_key": apiKey.String(),
	})
}
