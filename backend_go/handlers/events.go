package handlers

import (
	"context"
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
	Events     []eventResponse `json:"events"`
	NextBefore *time.Time      `json:"next_before"`
}

// List handles GET /api/monitors/{id}/events.
// Query params: limit (default 50, max 200), before (RFC3339 timestamp cursor).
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
		if parsed < 1 {
			parsed = eventsDefaultLimit
		}
		if parsed > eventsMaxLimit {
			parsed = eventsMaxLimit
		}
		limit = int32(parsed)
	}

	var before pgtype.Timestamptz
	if raw := r.URL.Query().Get("before"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			http.Error(w, "invalid before cursor; expected RFC3339 timestamp", http.StatusBadRequest)
			return
		}
		before = pgtype.Timestamptz{Time: t, Valid: true}
	}

	rows, err := h.Queries.ListMonitorEvents(r.Context(), sqlc.ListMonitorEventsParams{
		MonitorID: mid,
		UserID:    uid,
		Limit:     limit,
		Before:    before,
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
	if int32(len(rows)) == limit && len(rows) > 0 {
		t := rows[len(rows)-1].OccurredAt
		nextBefore = &t
	}

	writeJSON(w, http.StatusOK, listEventsResponse{
		Events:     events,
		NextBefore: nextBefore,
	})
}

// Compile-time check that *sqlc.Queries satisfies MonitorEventsQuerier.
var _ MonitorEventsQuerier = (*sqlc.Queries)(nil)
