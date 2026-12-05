package handlers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
)

const (
	eventsDefaultLimit = 50
	eventsMaxLimit     = 200
)

// MonitorEventsQuerier defines the database methods used by EventsHandler.
// *sqlc.Queries satisfies this interface.
type MonitorEventsQuerier interface {
	GetMonitorPage(ctx context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error)
	ListMonitorEvents(ctx context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error)
}

// EventsHandler holds dependencies for the per-monitor event log endpoint.
type EventsHandler struct {
	Queries MonitorEventsQuerier
}

type listEventsResponse struct {
	Events       []sqlc.ListMonitorEventsRow `json:"events"`
	NextBefore   *time.Time                  `json:"next_before"`
	NextBeforeID *uuid.UUID                  `json:"next_before_id"`
}

// publicEvent is the non-owner projection of an event row. It deliberately has
// no service_message / service_status fields, so those keys are absent from the
// JSON rather than present as null.
type publicEvent struct {
	ID         uuid.UUID `json:"id"`
	EventType  string    `json:"event_type"`
	OccurredAt time.Time `json:"occurred_at"`
}

type listPublicEventsResponse struct {
	Events       []publicEvent `json:"events"`
	NextBefore   *time.Time    `json:"next_before"`
	NextBeforeID *uuid.UUID    `json:"next_before_id"`
}

// List handles GET /api/monitors/{id}/events.
// Query params: limit (default 50, max 200); the cursor is the tuple
// (before, before_id) — both must be supplied together. before is RFC3339,
// before_id is a UUID.
// Owners may always read events. Anonymous and non-owner viewers may read them
// only while the monitor is public. Private and nonexistent monitors use the
// same generic 404 response. Service-reported text (service_message /
// service_status) is owner-only: non-owners receive publicEvent rows without
// those keys, and the query never returns 'custom' rows to them.
func (h *EventsHandler) List(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	mid, ok := publicMonitorID(w, r)
	if !ok {
		return
	}
	viewerID := optionalUserID(r)

	// This explicit access lookup distinguishes an accessible monitor with no
	// events from an inaccessible or nonexistent monitor. The event query below
	// repeats the visibility predicate as defense in depth.
	page, err := h.Queries.GetMonitorPage(r.Context(), sqlc.GetMonitorPageParams{
		ViewerUserID: viewerID,
		ID:           mid,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("authorize monitor events: %v", err)
		http.Error(w, "failed to list events", http.StatusInternalServerError)
		return
	}

	limit := int32(eventsDefaultLimit)
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return
		}
		if parsed < 1 || parsed > eventsMaxLimit {
			http.Error(w, fmt.Sprintf("limit must be between 1 and %d", eventsMaxLimit), http.StatusBadRequest)
			return
		}
		limit = int32(parsed)
	}

	// Cursor is the tuple (before, before_id). Both must be present together —
	// a lone timestamp cursor used to silently drop rows that shared the
	// page-boundary occurred_at.
	var before pgtype.Timestamptz
	var beforeID pgtype.UUID
	rawBefore := r.URL.Query().Get("before")
	rawBeforeID := r.URL.Query().Get("before_id")
	hasBefore := rawBefore != ""
	hasBeforeID := rawBeforeID != ""
	if hasBefore != hasBeforeID {
		http.Error(w, "before and before_id must be provided together", http.StatusBadRequest)
		return
	}
	if hasBefore {
		t, err := time.Parse(time.RFC3339Nano, rawBefore)
		if err != nil {
			http.Error(w, "invalid before cursor; expected RFC3339 timestamp", http.StatusBadRequest)
			return
		}
		id, err := uuid.Parse(rawBeforeID)
		if err != nil {
			http.Error(w, "invalid before_id cursor; expected UUID", http.StatusBadRequest)
			return
		}
		before = pgtype.Timestamptz{Time: t, Valid: true}
		beforeID = pgtype.UUID{Bytes: id, Valid: true}
	}

	rows, err := h.Queries.ListMonitorEvents(r.Context(), sqlc.ListMonitorEventsParams{
		MonitorID:    mid,
		ViewerUserID: viewerID,
		LimitCount:   limit,
		Before:       before,
		BeforeID:     beforeID,
	})
	if err != nil {
		log.Printf("list monitor events: %v", err)
		http.Error(w, "failed to list events", http.StatusInternalServerError)
		return
	}

	var nextBefore *time.Time
	var nextBeforeID *uuid.UUID
	if int32(len(rows)) == limit && len(rows) > 0 {
		last := rows[len(rows)-1]
		t := last.OccurredAt
		id := last.ID
		nextBefore = &t
		nextBeforeID = &id
	}

	if page.IsOwner.Valid && page.IsOwner.Bool {
		WriteJSON(w, http.StatusOK, listEventsResponse{
			Events:       rows,
			NextBefore:   nextBefore,
			NextBeforeID: nextBeforeID,
		})
		return
	}

	public := make([]publicEvent, len(rows))
	for i, row := range rows {
		public[i] = publicEvent{ID: row.ID, EventType: row.EventType, OccurredAt: row.OccurredAt}
	}
	WriteJSON(w, http.StatusOK, listPublicEventsResponse{
		Events:       public,
		NextBefore:   nextBefore,
		NextBeforeID: nextBeforeID,
	})
}

// Compile-time check that *sqlc.Queries satisfies MonitorEventsQuerier.
var _ MonitorEventsQuerier = (*sqlc.Queries)(nil)
