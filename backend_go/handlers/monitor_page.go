package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

const monitorNotFoundMessage = "monitor not found"

// monitorPageGetter runs the owner-or-public access check shared by every
// monitor-page read (page data, events, uptime).
type monitorPageGetter interface {
	GetMonitorPage(context.Context, sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error)
}

// MonitorPageQuerier is the database surface for the unified owner/public
// monitor page and its owner-only sharing setting.
type MonitorPageQuerier interface {
	monitorPageGetter
	GetPublicAccessSettings(context.Context, sqlc.GetPublicAccessSettingsParams) (bool, error)
	SetPublicAccess(context.Context, sqlc.SetPublicAccessParams) (bool, error)
}

// MonitorPageHandler serves the stable /monitor/{id} page data. Page reads
// allow owners or public monitors; sharing settings remain owner-only.
type MonitorPageHandler struct {
	Queries MonitorPageQuerier
}

type monitorPageResponse struct {
	OutageStartedAt        *time.Time `json:"outage_started_at"`
	OutageEndedAt          *time.Time `json:"outage_ended_at"`
	MonitoringGapStartedAt *time.Time `json:"monitoring_gap_started_at"`
	MonitoringGapEndedAt   *time.Time `json:"monitoring_gap_ended_at"`
	ID                     uuid.UUID  `json:"id"`
	Name                   string     `json:"name"`
	Status                 string     `json:"status"`
	LastHeartbeatAt        *time.Time `json:"last_heartbeat_at"`
	// Schedule only, for the page's deadline countdown.
	IntervalSec int32     `json:"interval_sec"`
	GracePeriod int32     `json:"grace_period"`
	ObservedAt  time.Time `json:"observed_at"`
	IsOwner     bool      `json:"is_owner"`
}

type publicAccessResponse struct {
	Enabled   bool    `json:"enabled"`
	PublicURL *string `json:"public_url"`
}

type setPublicAccessRequest struct {
	Enabled *bool `json:"enabled"`
}

func optionalUserID(r *http.Request) pgtype.UUID {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		return pgtype.UUID{}
	}
	id, err := uuid.Parse(user.UserID)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

// publicMonitorID deliberately maps malformed UUIDs to the same generic 404
// used by private and nonexistent monitors.
func publicMonitorID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
		return uuid.Nil, false
	}
	return id, true
}

// loadMonitorPage is the shared preamble of every monitor-page read: it sets
// the no-store/noindex headers, resolves {id} and the optional viewer, and
// runs the owner-or-public access check. Private, missing and malformed IDs
// all get the same generic 404. On failure it writes the response (failMsg
// for a 500) and returns false.
func loadMonitorPage(w http.ResponseWriter, r *http.Request, q monitorPageGetter, failMsg string) (page sqlc.GetMonitorPageRow, mid uuid.UUID, viewer pgtype.UUID, ok bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	mid, ok = publicMonitorID(w, r)
	if !ok {
		return page, mid, viewer, false
	}
	viewer = optionalUserID(r)
	page, err := q.GetMonitorPage(r.Context(), sqlc.GetMonitorPageParams{ViewerUserID: viewer, ID: mid})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
		return page, mid, viewer, false
	}
	if err != nil {
		log.Printf("%s: %v", failMsg, err)
		http.Error(w, failMsg, http.StatusInternalServerError)
		return page, mid, viewer, false
	}
	return page, mid, viewer, true
}

func publicAccessSettingsResponse(id uuid.UUID, enabled bool) publicAccessResponse {
	if !enabled {
		return publicAccessResponse{}
	}
	publicURL := "/monitor/" + id.String()
	return publicAccessResponse{Enabled: true, PublicURL: &publicURL}
}

// Show returns the minimal data shared by the owner and public versions of a
// monitor page. It never exposes the heartbeat key, owner ID, notification
// configuration, or the public-access flag itself.
func (h *MonitorPageHandler) Show(w http.ResponseWriter, r *http.Request) {
	monitor, _, _, ok := loadMonitorPage(w, r, h.Queries, "failed to get monitor")
	if !ok {
		return
	}
	WriteJSON(w, http.StatusOK, monitorPageResponse{
		ID:                     monitor.ID,
		Name:                   monitor.Name,
		Status:                 gapStatus(monitor.Status, monitor.TriggerAt, monitor.MonitoringGapStartedAt),
		MonitoringGapStartedAt: timestampPtr(monitor.MonitoringGapStartedAt),
		MonitoringGapEndedAt:   timestampPtr(monitor.MonitoringGapEndedAt),
		OutageStartedAt:        timestampPtr(monitor.OutageStartedAt),
		OutageEndedAt:          timestampPtr(monitor.OutageEndedAt),
		LastHeartbeatAt:        timestampPtr(monitor.LastPingAt),
		IntervalSec:            monitor.IntervalSec,
		GracePeriod:            monitor.GracePeriod,
		ObservedAt:             monitor.ObservedAt,
		IsOwner:                monitor.IsOwner.Valid && monitor.IsOwner.Bool,
	})
}

// GetPublicAccess returns the owner-only sharing setting for a monitor.
func (h *MonitorPageHandler) GetPublicAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := publicMonitorID(w, r)
	if !ok {
		return
	}

	enabled, err := h.Queries.GetPublicAccessSettings(r.Context(), sqlc.GetPublicAccessSettingsParams{
		ID: mid, UserID: uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to get public access", http.StatusInternalServerError)
		return
	}
	WriteJSON(w, http.StatusOK, publicAccessSettingsResponse(mid, enabled))
}

// SetPublicAccess enables or disables public reads while keeping the monitor's
// stable primary-key URL unchanged. SQL scopes the mutation to the owner.
func (h *MonitorPageHandler) SetPublicAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := publicMonitorID(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request setPublicAccessRequest
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if request.Enabled == nil {
		http.Error(w, "enabled is required", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		http.Error(w, "request body must contain one JSON object", http.StatusBadRequest)
		return
	}

	enabled, err := h.Queries.SetPublicAccess(r.Context(), sqlc.SetPublicAccessParams{
		IsPublic: *request.Enabled,
		ID:       mid,
		UserID:   uid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "failed to set public access", http.StatusInternalServerError)
		return
	}
	WriteJSON(w, http.StatusOK, publicAccessSettingsResponse(mid, enabled))
}

var _ MonitorPageQuerier = (*sqlc.Queries)(nil)
