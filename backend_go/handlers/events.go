package handlers

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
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
	ListMonitorEvents(ctx context.Context, arg sqlc.ListMonitorEventsParams) ([]sqlc.ListMonitorEventsRow, error)
}

// EventsHandler holds dependencies for the per-monitor event log endpoint.
type EventsHandler struct {
	Queries MonitorEventsQuerier
}

type eventResponse struct {
	ID         uuid.UUID `json:"id"`
	EventType  string    `json:"event_type"`
	OccurredAt time.Time `json:"occurred_at"`
}

type listEventsResponse struct {
	Events       []eventResponse `json:"events"`
	NextBefore   *time.Time      `json:"next_before"`
	NextBeforeID *uuid.UUID      `json:"next_before_id"`
}

// List handles GET /api/monitors/{id}/events.
// Query params: limit (default 50, max 200); the cursor is the tuple
// (before, before_id) — both must be supplied together. before is RFC3339,
// before_id is a UUID.
// Ownership is enforced at the query layer via JOIN monitors ON user_id.
// An unowned or nonexistent monitor returns an empty page (next_before=null) —
// indistinguishable from "no events yet," which is the safer default than 404
// since it doesn't leak existence.
func (h *EventsHandler) List(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	mid, ok := monitorID(w, r)
	if !ok {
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
	if (rawBefore == "") != (rawBeforeID == "") {
		http.Error(w, "before and before_id must be provided together", http.StatusBadRequest)
		return
	}
	if rawBefore != "" {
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
		MonitorID: mid,
		UserID:    uid,
		Limit:     limit,
		Before:    before,
		BeforeID:  beforeID,
	})
	if err != nil {
		log.Printf("list monitor events: %v", err)
		http.Error(w, "failed to list events", http.StatusInternalServerError)
		return
	}

	events := make([]eventResponse, len(rows))
	for i, r := range rows {
		events[i] = eventResponse{
			ID:         r.ID,
			EventType:  r.EventType,
			OccurredAt: r.OccurredAt,
		}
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

	writeJSON(w, http.StatusOK, listEventsResponse{
		Events:       events,
		NextBefore:   nextBefore,
		NextBeforeID: nextBeforeID,
	})
}

// Compile-time check that *sqlc.Queries satisfies MonitorEventsQuerier.
var _ MonitorEventsQuerier = (*sqlc.Queries)(nil)
