package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// discordSnowflakeRe matches a valid Discord snowflake ID (17-21 digits).
var discordSnowflakeRe = regexp.MustCompile(`^\d{17,21}$`)

// TxBeginner abstracts transaction creation. *pgxpool.Pool satisfies this.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Querier defines the database methods used by ServerHandler.
// *sqlc.Queries satisfies this interface.
type Querier interface {
	LockUser(ctx context.Context, id uuid.UUID) error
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
	Pool    TxBeginner // nil-safe: if nil, Create runs without a transaction (tests).
}

// monitorResponse is the public representation of a monitor.
// api_key is deliberately omitted — it's only returned on Create and Rotate.
type monitorResponse struct {
	MonitoringGapStartedAt *time.Time `json:"monitoring_gap_started_at"`
	MonitoringGapEndedAt   *time.Time `json:"monitoring_gap_ended_at"`
	ID                 uuid.UUID  `json:"id"`
	UserID             uuid.UUID  `json:"user_id"`
	Name               string     `json:"name"`
	IntervalSec        int32      `json:"interval_sec"`
	GracePeriod        int32      `json:"grace_period"`
	Status             string     `json:"status"`
	LastPingAt         *time.Time `json:"last_ping_at"`
	CreatedAt          time.Time  `json:"created_at"`
	NotifyEmail        bool       `json:"notify_email"`
	NotifyDiscord      bool       `json:"notify_discord"`
	DiscordChannelID   *string    `json:"discord_channel_id"`
	NotifySlack        bool       `json:"notify_slack"`
	SlackChannelID     *string    `json:"slack_channel_id"`
	SlackWorkspaceID   *string    `json:"slack_workspace_id"`
	SlackWorkspaceName *string    `json:"slack_workspace_name,omitempty"`
}

// monitorWithKeyResponse is returned only when a monitor is created, when the
// heartbeat key is shown once. Keeping this separate from sqlc.Monitor prevents
// newly added database-only fields from accidentally becoming API fields.
type monitorWithKeyResponse struct {
	monitorResponse
	APIKey string `json:"api_key"`
}

// pgtextPtr converts a pgtype.Text to *string, returning nil if not valid.
func pgtextPtr(t pgtype.Text) *string {
	if t.Valid {
		return &t.String
	}
	return nil
}

func gapStatus(status string, deadline, gap pgtype.Timestamptz) string {
	if status == sqlc.MonitorStatusActive && gap.Valid && deadline.Valid && !deadline.Time.After(time.Now()) {
		return "unknown"
	}
	return status
}

func timestampPtr(t pgtype.Timestamptz) *time.Time {
	if t.Valid {
		return &t.Time
	}
	return nil
}

func toMonitorResponse(m sqlc.Monitor) monitorResponse {
	var lastPing *time.Time
	if m.LastPingAt.Valid {
		lastPing = &m.LastPingAt.Time
	}
	return monitorResponse{
		ID:               m.ID,
		UserID:           m.UserID,
		Name:             m.Name,
		IntervalSec:      m.IntervalSec,
		GracePeriod:      m.GracePeriod,
		Status:                 gapStatus(m.Status, m.TriggerAt, m.MonitoringGapStartedAt),
		MonitoringGapStartedAt: timestampPtr(m.MonitoringGapStartedAt),
		MonitoringGapEndedAt:   timestampPtr(m.MonitoringGapEndedAt),
		LastPingAt:       lastPing,
		CreatedAt:        m.CreatedAt,
		NotifyEmail:      m.NotifyEmail,
		NotifyDiscord:    m.NotifyDiscord,
		DiscordChannelID: pgtextPtr(m.DiscordChannelID),
		NotifySlack:      m.NotifySlack,
		SlackChannelID:   pgtextPtr(m.SlackChannelID),
		SlackWorkspaceID: pgtextPtr(m.SlackWorkspaceID),
	}
}

// listRowLike is satisfied by all three sqlc-generated ListMonitorsByUserIDBy*Row
// types. Since sqlc generates separate types with identical fields, this
// interface lets us write a single conversion function instead of three.
type listRowLike interface {
	~struct {
		ID                 uuid.UUID          `json:"id"`
		ApiKey             uuid.UUID          `json:"api_key"`
		UserID             uuid.UUID          `json:"user_id"`
		Name               string             `json:"name"`
		IntervalSec        int32              `json:"interval_sec"`
		GracePeriod        int32              `json:"grace_period"`
		Status             string             `json:"status"`
		LastPingAt         pgtype.Timestamptz `json:"last_ping_at"`
		CreatedAt          time.Time          `json:"created_at"`
		NotifyEmail        bool               `json:"notify_email"`
		NotifyDiscord      bool               `json:"notify_discord"`
		DiscordChannelID   pgtype.Text        `json:"discord_channel_id"`
		NotifySlack        bool               `json:"notify_slack"`
		SlackChannelID     pgtype.Text        `json:"slack_channel_id"`
		SlackWorkspaceID   pgtype.Text        `json:"slack_workspace_id"`
		TriggerAt          pgtype.Timestamptz `json:"trigger_at"`
		IsPublic           bool               `json:"is_public"`
		MonitoringGapStartedAt pgtype.Timestamptz `json:"monitoring_gap_started_at"`
		MonitoringGapEndedAt   pgtype.Timestamptz `json:"monitoring_gap_ended_at"`
		SlackWorkspaceName pgtype.Text        `json:"slack_workspace_name"`
		TotalCount         int64              `json:"total_count"`
	}
}

// listRow holds the fields common to all ListMonitorsByUserIDBy* row types.
type listRow struct {
	ID                 uuid.UUID
	UserID             uuid.UUID
	Name               string
	IntervalSec        int32
	GracePeriod        int32
	Status             string
	LastPingAt         pgtype.Timestamptz
	CreatedAt          time.Time
	NotifyEmail        bool
	NotifyDiscord      bool
	DiscordChannelID   pgtype.Text
	NotifySlack        bool
	SlackChannelID     pgtype.Text
	SlackWorkspaceID   pgtype.Text
	TriggerAt          pgtype.Timestamptz
	MonitoringGapStartedAt pgtype.Timestamptz
	MonitoringGapEndedAt   pgtype.Timestamptz
	SlackWorkspaceName pgtype.Text
	TotalCount         int64
}

// toListRow converts any sqlc-generated list row type to the unified listRow.
func toListRow[T listRowLike](r T) listRow {
	// The type constraint guarantees identical field layout, so we convert
	// via the underlying struct type.
	type raw struct {
		ID                 uuid.UUID          `json:"id"`
		ApiKey             uuid.UUID          `json:"api_key"`
		UserID             uuid.UUID          `json:"user_id"`
		Name               string             `json:"name"`
		IntervalSec        int32              `json:"interval_sec"`
		GracePeriod        int32              `json:"grace_period"`
		Status             string             `json:"status"`
		LastPingAt         pgtype.Timestamptz `json:"last_ping_at"`
		CreatedAt          time.Time          `json:"created_at"`
		NotifyEmail        bool               `json:"notify_email"`
		NotifyDiscord      bool               `json:"notify_discord"`
		DiscordChannelID   pgtype.Text        `json:"discord_channel_id"`
		NotifySlack        bool               `json:"notify_slack"`
		SlackChannelID     pgtype.Text        `json:"slack_channel_id"`
		SlackWorkspaceID   pgtype.Text        `json:"slack_workspace_id"`
		TriggerAt          pgtype.Timestamptz `json:"trigger_at"`
		IsPublic           bool               `json:"is_public"`
		MonitoringGapStartedAt pgtype.Timestamptz `json:"monitoring_gap_started_at"`
		MonitoringGapEndedAt   pgtype.Timestamptz `json:"monitoring_gap_ended_at"`
		SlackWorkspaceName pgtype.Text        `json:"slack_workspace_name"`
		TotalCount         int64              `json:"total_count"`
	}
	v := raw(r)
	return listRow{
		ID:                 v.ID,
		UserID:             v.UserID,
		Name:               v.Name,
		IntervalSec:        v.IntervalSec,
		GracePeriod:        v.GracePeriod,
		Status:             v.Status,
		LastPingAt:         v.LastPingAt,
		CreatedAt:          v.CreatedAt,
		NotifyEmail:        v.NotifyEmail,
		NotifyDiscord:      v.NotifyDiscord,
		DiscordChannelID:   v.DiscordChannelID,
		NotifySlack:        v.NotifySlack,
		SlackChannelID:     v.SlackChannelID,
		SlackWorkspaceID:   v.SlackWorkspaceID,
		TriggerAt:          v.TriggerAt,
		MonitoringGapStartedAt: v.MonitoringGapStartedAt,
		MonitoringGapEndedAt:   v.MonitoringGapEndedAt,
		SlackWorkspaceName: v.SlackWorkspaceName,
		TotalCount:         v.TotalCount,
	}
}

// toListRows converts a slice of any sqlc-generated list row type to []listRow.
func toListRows[T listRowLike](rows []T) []listRow {
	out := make([]listRow, len(rows))
	for i, r := range rows {
		out[i] = toListRow(r)
	}
	return out
}

func listRowToResponse(r listRow) monitorResponse {
	var lastPing *time.Time
	if r.LastPingAt.Valid {
		lastPing = &r.LastPingAt.Time
	}
	var slackWorkspaceName *string
	if r.SlackWorkspaceName.Valid && r.SlackWorkspaceName.String != "" {
		slackWorkspaceName = &r.SlackWorkspaceName.String
	}
	return monitorResponse{
		ID:                 r.ID,
		UserID:             r.UserID,
		Name:               r.Name,
		IntervalSec:        r.IntervalSec,
		GracePeriod:        r.GracePeriod,
		Status:                 gapStatus(r.Status, r.TriggerAt, r.MonitoringGapStartedAt),
		MonitoringGapStartedAt: timestampPtr(r.MonitoringGapStartedAt),
		MonitoringGapEndedAt:   timestampPtr(r.MonitoringGapEndedAt),
		LastPingAt:         lastPing,
		CreatedAt:          r.CreatedAt,
		NotifyEmail:        r.NotifyEmail,
		NotifyDiscord:      r.NotifyDiscord,
		DiscordChannelID:   pgtextPtr(r.DiscordChannelID),
		NotifySlack:        r.NotifySlack,
		SlackChannelID:     pgtextPtr(r.SlackChannelID),
		SlackWorkspaceID:   pgtextPtr(r.SlackWorkspaceID),
		SlackWorkspaceName: slackWorkspaceName,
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
		return toListRows(rows), nil

	case "status":
		rows, err := h.Queries.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{
			UserID: uid, Limit: limit, Offset: offset, Search: search,
		})
		if err != nil {
			return nil, err
		}
		return toListRows(rows), nil

	default: // "created"
		rows, err := h.Queries.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
			UserID: uid, Limit: limit, Offset: offset, Search: search,
		})
		if err != nil {
			return nil, err
		}
		return toListRows(rows), nil
	}
}

type serverRequest struct {
	Name             string   `json:"name"`
	IntervalSec      int32    `json:"interval_sec"`
	GracePeriod      int32    `json:"grace_period"`
	NotifyChannels   []string `json:"notify_channels"`
	DiscordChannelID *string  `json:"discord_channel_id"`
	SlackChannelID   *string  `json:"slack_channel_id"`
	SlackWorkspaceID *string  `json:"slack_workspace_id"`
}

// hasChannel returns true if the given channel name is in NotifyChannels.
func (req *serverRequest) hasChannel(name string) bool {
	for _, ch := range req.NotifyChannels {
		if ch == name {
			return true
		}
	}
	return false
}

// discordChannelPG returns a pgtype.Text for the discord_channel_id column.
func (req *serverRequest) discordChannelPG() pgtype.Text {
	if req.DiscordChannelID != nil && *req.DiscordChannelID != "" {
		return pgtype.Text{String: *req.DiscordChannelID, Valid: true}
	}
	return pgtype.Text{}
}

// slackChannelPG returns a pgtype.Text for the slack_channel_id column.
func (req *serverRequest) slackChannelPG() pgtype.Text {
	if req.SlackChannelID != nil && *req.SlackChannelID != "" {
		return pgtype.Text{String: *req.SlackChannelID, Valid: true}
	}
	return pgtype.Text{}
}

// slackWorkspacePG returns a pgtype.Text for the slack_workspace_id column.
func (req *serverRequest) slackWorkspacePG() pgtype.Text {
	if req.SlackWorkspaceID != nil && *req.SlackWorkspaceID != "" {
		return pgtype.Text{String: *req.SlackWorkspaceID, Valid: true}
	}
	return pgtype.Text{}
}

// validate returns an error message if the request is invalid, or "" if valid.
// maxNameLen is the maximum allowed length for a server name.
const maxNameLen = 255

// Heartbeat interval and grace limits. The stale checker polls every 10s and
// nginx allows 10 heartbeats per minute per key, so shorter intervals can't be
// honoured. The upper bounds keep the deadline math sane; grace beyond 100
// misses changes nothing because the grace window is capped at one hour.
const (
	minIntervalSec = 10
	maxIntervalSec = 30 * 24 * 60 * 60 // 30 days
	maxGracePeriod = 100
)

func (req *serverRequest) validate() string {
	if req.NotifyChannels == nil {
		req.NotifyChannels = []string{"email"}
	}
	if len(req.NotifyChannels) == 0 {
		return "at least one notification channel must be enabled"
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return "name is required"
	}
	if len(req.Name) > maxNameLen {
		return "name must be 255 characters or fewer"
	}
	if req.IntervalSec < minIntervalSec {
		return fmt.Sprintf("interval_sec must be at least %d seconds", minIntervalSec)
	}
	if req.IntervalSec > maxIntervalSec {
		return fmt.Sprintf("interval_sec must be at most %d seconds (30 days)", maxIntervalSec)
	}
	if req.GracePeriod < 1 || req.GracePeriod > maxGracePeriod {
		return fmt.Sprintf("grace_period must be between 1 and %d", maxGracePeriod)
	}
	if req.DiscordChannelID != nil && *req.DiscordChannelID != "" && !discordSnowflakeRe.MatchString(*req.DiscordChannelID) {
		return "discord_channel_id must be a valid snowflake ID (17-21 digits)"
	}
	if req.SlackChannelID != nil && *req.SlackChannelID != "" && !notify.ValidSlackChannelID(*req.SlackChannelID) {
		return "slack_channel_id must be a valid Slack channel ID"
	}
	if req.SlackWorkspaceID != nil && *req.SlackWorkspaceID != "" && !slackWorkspaceIDRe.MatchString(*req.SlackWorkspaceID) {
		return "slack_workspace_id must be a valid Slack workspace ID"
	}
	if req.hasChannel("slack") {
		if req.SlackWorkspaceID == nil || *req.SlackWorkspaceID == "" {
			return "slack_workspace_id is required when Slack notifications are enabled"
		}
		if req.SlackChannelID == nil || *req.SlackChannelID == "" {
			return "slack_channel_id is required when Slack notifications are enabled"
		}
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

	writeJSON(w, http.StatusCreated, monitorWithKeyResponse{
		monitorResponse: toMonitorResponse(monitor),
		APIKey:          monitor.ApiKey.String(),
	})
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
	// Lock the user row in its own statement first, so the count below sees any
	// monitor a concurrent create committed while we waited (see LockUser).
	if err := q.LockUser(ctx, uid); err != nil {
		return sqlc.Monitor{}, false, err
	}
	limit, err := q.CheckMonitorLimit(ctx, uid)
	if err != nil {
		return sqlc.Monitor{}, false, err
	}
	if limit.MonitorLimit.Valid && limit.MonitorCount >= limit.MonitorLimit.Int32 {
		return sqlc.Monitor{}, true, nil
	}

	monitor, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID:           uid,
		Name:             req.Name,
		IntervalSec:      req.IntervalSec,
		GracePeriod:      req.GracePeriod,
		NotifyEmail:      req.hasChannel("email"),
		NotifyDiscord:    req.hasChannel("discord"),
		DiscordChannelID: req.discordChannelPG(),
		NotifySlack:      req.hasChannel("slack"),
		SlackChannelID:   req.slackChannelPG(),
		SlackWorkspaceID: req.slackWorkspacePG(),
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

	// UpdateMonitor has AND user_id = $11 — ownership enforced at query level.
	monitor, err := h.Queries.UpdateMonitor(r.Context(), sqlc.UpdateMonitorParams{
		ID:               mid,
		Name:             req.Name,
		IntervalSec:      req.IntervalSec,
		GracePeriod:      req.GracePeriod,
		NotifyEmail:      req.hasChannel("email"),
		NotifyDiscord:    req.hasChannel("discord"),
		DiscordChannelID: req.discordChannelPG(),
		NotifySlack:      req.hasChannel("slack"),
		SlackChannelID:   req.slackChannelPG(),
		SlackWorkspaceID: req.slackWorkspacePG(),
		UserID:           uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to update monitor", http.StatusInternalServerError)
		return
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
