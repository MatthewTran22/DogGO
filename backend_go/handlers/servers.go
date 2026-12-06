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
	"watchemgo/features"
	"watchemgo/notify"
)

// discordSnowflakeRe matches a valid Discord snowflake ID (17-21 digits).
var discordSnowflakeRe = regexp.MustCompile(`^\d{17,21}$`)

// TxBeginner abstracts transaction creation. *pgxpool.Pool satisfies this.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// WithTx runs fn with a transaction-bound *sqlc.Queries and commits only if fn
// returns nil; any error rolls back and is returned unchanged.
func WithTx(ctx context.Context, db TxBeginner, fn func(*sqlc.Queries) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(sqlc.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Querier defines the database methods used by ServerHandler.
// *sqlc.Queries satisfies this interface.
type Querier interface {
	LockUser(ctx context.Context, id uuid.UUID) error
	CheckMonitorLimit(ctx context.Context, userID uuid.UUID) (sqlc.CheckMonitorLimitRow, error)
	GetMonitorUsage(ctx context.Context, userID uuid.UUID) (sqlc.GetMonitorUsageRow, error)
	CreateMonitor(ctx context.Context, arg sqlc.CreateMonitorParams) (sqlc.MonitorsLive, error)
	ListMonitorsByUserID(ctx context.Context, arg sqlc.ListMonitorsByUserIDParams) ([]sqlc.ListMonitorsByUserIDRow, error)
	GetMonitor(ctx context.Context, arg sqlc.GetMonitorParams) (sqlc.MonitorsLive, error)
	UpdateMonitor(ctx context.Context, arg sqlc.UpdateMonitorParams) (sqlc.MonitorsLive, error)
	DeleteMonitor(ctx context.Context, arg sqlc.DeleteMonitorParams) (pgconn.CommandTag, error)
	RotateAPIKey(ctx context.Context, arg sqlc.RotateAPIKeyParams) (uuid.UUID, error)
}

// ServerHandler holds dependencies for server management endpoints.
type ServerHandler struct {
	Queries  Querier
	Pool     TxBeginner   // nil-safe: if nil, Create runs without a transaction (tests).
	Features features.Set // alert channels that are on
}

// monitorResponse is the public representation of a monitor.
// api_key is deliberately omitted — it's only returned on Create and Rotate.
type monitorResponse struct {
	MonitoringGapStartedAt *time.Time `json:"monitoring_gap_started_at"`
	MonitoringGapEndedAt   *time.Time `json:"monitoring_gap_ended_at"`
	ID                     uuid.UUID  `json:"id"`
	UserID                 uuid.UUID  `json:"user_id"`
	Name                   string     `json:"name"`
	IntervalSec            int32      `json:"interval_sec"`
	GracePeriod            int32      `json:"grace_period"`
	Status                 string     `json:"status"`
	LastPingAt             *time.Time `json:"last_ping_at"`
	DueAt                  *time.Time `json:"due_at"`
	DeadlineAt             *time.Time `json:"deadline_at"`
	CreatedAt              time.Time  `json:"created_at"`
	NotifyEmail            bool       `json:"notify_email"`
	NotifyDiscord          bool       `json:"notify_discord"`
	DiscordChannelID       *string    `json:"discord_channel_id"`
	NotifySlack            bool       `json:"notify_slack"`
	SlackChannelID         *string    `json:"slack_channel_id"`
	SlackWorkspaceID       *string    `json:"slack_workspace_id"`
	SlackWorkspaceName     *string    `json:"slack_workspace_name,omitempty"`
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

// nonEmpty reports whether an optional request field was sent with a value.
func nonEmpty(p *string) bool {
	return p != nil && *p != ""
}

// optText maps an optional request field to a nullable column: absent or
// empty is NULL.
func optText(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return nullableText(*p)
}

func timestampPtr(t pgtype.Timestamptz) *time.Time {
	if t.Valid {
		return &t.Time
	}
	return nil
}

// toMonitorResponse reads the monitors_live view, so status, due time and
// deadline are the values computed in SQL.
func toMonitorResponse(m sqlc.MonitorsLive) monitorResponse {
	return monitorResponse{
		ID:                     m.ID,
		UserID:                 m.UserID,
		Name:                   m.Name,
		IntervalSec:            m.IntervalSec,
		GracePeriod:            m.GracePeriod,
		Status:                 m.EffectiveStatus,
		MonitoringGapStartedAt: timestampPtr(m.MonitoringGapStartedAt),
		MonitoringGapEndedAt:   timestampPtr(m.MonitoringGapEndedAt),
		LastPingAt:             timestampPtr(m.LastPingAt),
		DueAt:                  timestampPtr(m.DueAt),
		DeadlineAt:             timestampPtr(m.DeadlineAt),
		CreatedAt:              m.CreatedAt,
		NotifyEmail:            m.NotifyEmail,
		NotifyDiscord:          m.NotifyDiscord,
		DiscordChannelID:       pgtextPtr(m.DiscordChannelID),
		NotifySlack:            m.NotifySlack,
		SlackChannelID:         pgtextPtr(m.SlackChannelID),
		SlackWorkspaceID:       pgtextPtr(m.SlackWorkspaceID),
	}
}

// toListResponse converts a dashboard list row to its API shape. An empty
// Slack team name is treated as absent.
func toListResponse(r sqlc.ListMonitorsByUserIDRow) monitorResponse {
	resp := toMonitorResponse(r.MonitorsLive)
	if r.SlackWorkspaceName.Valid && r.SlackWorkspaceName.String != "" {
		resp.SlackWorkspaceName = &r.SlackWorkspaceName.String
	}
	return resp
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

type serverRequest struct {
	Name             string   `json:"name"`
	IntervalSec      int32    `json:"interval_sec"`
	GracePeriod      int32    `json:"grace_period"`
	NotifyChannels   []string `json:"notify_channels"`
	DiscordChannelID *string  `json:"discord_channel_id"`
	SlackChannelID   *string  `json:"slack_channel_id"`
	SlackWorkspaceID *string  `json:"slack_workspace_id"`

	// channels is NotifyChannels parsed by validate, keyed by channel name.
	channels map[string]bool
}

// maxNameLen is the maximum allowed length for a server name.
const maxNameLen = 255

// Heartbeat interval and grace limits. The stale checker polls every 10s and
// nginx allows 10 heartbeats per minute per key, so shorter intervals can't be
// honoured. The upper bounds keep the deadline math sane; grace beyond 100
// misses changes nothing because the grace window is capped at one hour.
const (
	minIntervalSec = 10
	maxIntervalSec = 24 * 60 * 60 // 24 hours
	maxGracePeriod = 100
)

// validate returns an error message if the request is invalid, or "" if valid.
// feats are the alert channels that are on; omitting notify_channels picks the
// first of them.
func (req *serverRequest) validate(feats features.Set) string {
	if req.NotifyChannels == nil {
		on := feats.List()
		if len(on) == 0 {
			return "no notification channels are turned on"
		}
		req.NotifyChannels = on[:1]
	}
	if len(req.NotifyChannels) == 0 {
		return "at least one notification channel must be enabled"
	}
	req.channels = map[string]bool{}
	for _, ch := range req.NotifyChannels {
		switch ch {
		case notify.ChannelEmail, notify.ChannelDiscord, notify.ChannelSlack:
			if !feats.On(ch) {
				return fmt.Sprintf("notification channel %q is turned off", ch)
			}
			req.channels[ch] = true
		default:
			return fmt.Sprintf("unknown notification channel %q", ch)
		}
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
		return fmt.Sprintf("interval_sec must be at most %d seconds (24 hours)", maxIntervalSec)
	}
	if req.GracePeriod < 1 || req.GracePeriod > maxGracePeriod {
		return fmt.Sprintf("grace_period must be between 1 and %d", maxGracePeriod)
	}
	if nonEmpty(req.DiscordChannelID) && !discordSnowflakeRe.MatchString(*req.DiscordChannelID) {
		return "discord_channel_id must be a valid snowflake ID (17-21 digits)"
	}
	if nonEmpty(req.SlackChannelID) && !notify.ValidSlackChannelID(*req.SlackChannelID) {
		return "slack_channel_id must be a valid Slack channel ID"
	}
	if nonEmpty(req.SlackWorkspaceID) && !slackWorkspaceIDRe.MatchString(*req.SlackWorkspaceID) {
		return "slack_workspace_id must be a valid Slack workspace ID"
	}
	if req.channels[notify.ChannelSlack] {
		if !nonEmpty(req.SlackWorkspaceID) {
			return "slack_workspace_id is required when Slack notifications are enabled"
		}
		if !nonEmpty(req.SlackChannelID) {
			return "slack_channel_id is required when Slack notifications are enabled"
		}
	}
	return ""
}

// sessionUser returns the session user injected by auth middleware and its
// parsed DB UUID. Writes 401 "not authenticated" if middleware didn't inject a
// user, or "invalid session" if the user_id can't be parsed as a UUID.
func sessionUser(w http.ResponseWriter, r *http.Request) (auth.SessionUser, uuid.UUID, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return auth.SessionUser{}, uuid.Nil, false
	}
	id, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid session", http.StatusUnauthorized)
		return auth.SessionUser{}, uuid.Nil, false
	}
	return user, id, true
}

// userID is sessionUser for handlers that only need the DB UUID.
func userID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	_, id, ok := sessionUser(w, r)
	return id, ok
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
func decodeAndValidate(w http.ResponseWriter, r *http.Request, feats features.Set) (serverRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)
	var req serverRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return req, false
	}
	if msg := req.validate(feats); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return req, false
	}
	return req, true
}

// perPage is the number of monitors returned per page.
const perPage = 5

// WriteJSON encodes v as JSON and writes it with the given status code.
// Logs an error if encoding fails (status code can't be changed at that point).
func WriteJSON(w http.ResponseWriter, status int, v any) {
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

	req, ok := decodeAndValidate(w, r, h.Features)
	if !ok {
		return
	}

	var (
		monitor  sqlc.MonitorsLive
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

	WriteJSON(w, http.StatusCreated, monitorWithKeyResponse{
		monitorResponse: toMonitorResponse(monitor),
		APIKey:          monitor.ApiKey.String(),
	})
}

// createInTx wraps the limit check and monitor insert in a single transaction.
// The FOR UPDATE on the user row serializes concurrent creates for the same user.
func (h *ServerHandler) createInTx(ctx context.Context, uid uuid.UUID, req serverRequest) (sqlc.MonitorsLive, bool, error) {
	var monitor sqlc.MonitorsLive
	var limitHit bool
	err := WithTx(ctx, h.Pool, func(q *sqlc.Queries) error {
		var err error
		monitor, limitHit, err = h.createMonitor(ctx, q, uid, req)
		if err == nil && limitHit {
			return errLimitHit // roll back; nothing was written
		}
		return err
	})
	if errors.Is(err, errLimitHit) {
		return sqlc.MonitorsLive{}, true, nil
	}
	if err != nil {
		return sqlc.MonitorsLive{}, false, err
	}
	return monitor, false, nil
}

// errLimitHit rolls back createInTx when the user is at their monitor limit.
var errLimitHit = errors.New("monitor limit reached")

// createMonitor checks the monitor limit and inserts a new monitor.
// It works with any Querier (real *sqlc.Queries or a mock).
func (h *ServerHandler) createMonitor(ctx context.Context, q Querier, uid uuid.UUID, req serverRequest) (sqlc.MonitorsLive, bool, error) {
	// Lock the user row in its own statement first, so the count below sees any
	// monitor a concurrent create committed while we waited (see LockUser).
	if err := q.LockUser(ctx, uid); err != nil {
		return sqlc.MonitorsLive{}, false, err
	}
	limit, err := q.CheckMonitorLimit(ctx, uid)
	if err != nil {
		return sqlc.MonitorsLive{}, false, err
	}
	if limit.MonitorLimit.Valid && limit.MonitorCount >= limit.MonitorLimit.Int32 {
		return sqlc.MonitorsLive{}, true, nil
	}

	monitor, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID:           uid,
		Name:             req.Name,
		IntervalSec:      req.IntervalSec,
		GracePeriod:      req.GracePeriod,
		NotifyEmail:      req.channels[notify.ChannelEmail],
		NotifyDiscord:    req.channels[notify.ChannelDiscord],
		DiscordChannelID: optText(req.DiscordChannelID),
		NotifySlack:      req.channels[notify.ChannelSlack],
		SlackChannelID:   optText(req.SlackChannelID),
		SlackWorkspaceID: optText(req.SlackWorkspaceID),
	})
	if err != nil {
		return sqlc.MonitorsLive{}, false, err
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

	rows, err := h.Queries.ListMonitorsByUserID(r.Context(), sqlc.ListMonitorsByUserIDParams{
		UserID: uid, Search: search, Sort: sort, PageLimit: perPage, PageOffset: offset,
	})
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

	servers := make([]monitorResponse, len(rows))
	for i, row := range rows {
		servers[i] = toListResponse(row)
	}

	WriteJSON(w, http.StatusOK, listResponse{
		Servers:      servers,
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
	row, err := h.Queries.GetMonitor(r.Context(), sqlc.GetMonitorParams{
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

	WriteJSON(w, http.StatusOK, toMonitorResponse(row))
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

	req, ok := decodeAndValidate(w, r, h.Features)
	if !ok {
		return
	}

	// UpdateMonitor has AND user_id = $11 — ownership enforced at query level.
	monitor, err := h.Queries.UpdateMonitor(r.Context(), sqlc.UpdateMonitorParams{
		ID:               mid,
		Name:             req.Name,
		IntervalSec:      req.IntervalSec,
		GracePeriod:      req.GracePeriod,
		EmailOn:          h.Features.On(notify.ChannelEmail),
		NotifyEmail:      req.channels[notify.ChannelEmail],
		DiscordOn:        h.Features.On(notify.ChannelDiscord),
		NotifyDiscord:    req.channels[notify.ChannelDiscord],
		DiscordChannelID: optText(req.DiscordChannelID),
		SlackOn:          h.Features.On(notify.ChannelSlack),
		NotifySlack:      req.channels[notify.ChannelSlack],
		SlackChannelID:   optText(req.SlackChannelID),
		SlackWorkspaceID: optText(req.SlackWorkspaceID),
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

	WriteJSON(w, http.StatusOK, toMonitorResponse(monitor))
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

	WriteJSON(w, http.StatusOK, map[string]string{
		"api_key": apiKey.String(),
	})
}
