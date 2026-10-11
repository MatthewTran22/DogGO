-- name: ListMonitorEvents :many
-- Returns events for an accessible monitor newest-first, with optional cursor
-- pagination. The join repeats the owner-or-public rule at the query layer as
-- defense in depth. Handlers first call GetMonitorPage so an inaccessible or
-- nonexistent monitor returns a generic 404 even when it has no events.
-- Cursor is the tuple (occurred_at, id): when two events share the same
-- occurred_at, id breaks the tie. A bare timestamp cursor would silently drop
-- rows whose occurred_at equals the page boundary.
-- 'custom' rows are the only ones carrying service_message / service_status,
-- and that text is owner-only: non-owner viewers never receive 'custom' rows.
-- The filter lives here (not in Go) so LIMIT and the pagination cursor stay
-- correct — filtering after the query would return short pages.
SELECT e.id, e.event_type, e.occurred_at, e.service_message, e.service_status
FROM monitor_events e
JOIN monitors m ON m.id = e.monitor_id
WHERE e.monitor_id = $1
  AND (
    m.is_public
    OR m.user_id = sqlc.narg('viewer_user_id')::uuid
  )
  AND (
    e.event_type <> 'custom'
    OR m.user_id = sqlc.narg('viewer_user_id')::uuid
  )
  AND (
    sqlc.narg('before')::timestamptz IS NULL
    OR (e.occurred_at, e.id) < (sqlc.narg('before')::timestamptz, sqlc.narg('before_id')::uuid)
  )
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT @limit_count;

-- name: InsertMonitorEvent :exec
-- Inserts a single event row. Called by the heartbeat handler after a
-- successful state transition (pending→active = first_ping; down→active = recovery),
-- and for 'custom' events when the heartbeat body carried a service-reported
-- message/status. service_message and service_status are NULL for every event
-- type except 'custom', and either one may be NULL on a 'custom' row — the
-- caller may send only a message or only a status.
INSERT INTO monitor_events (monitor_id, event_type, service_message, service_status)
VALUES (@monitor_id, @event_type, sqlc.narg('service_message'), sqlc.narg('service_status'));

-- name: BatchInsertDownEvents :exec
-- Bulk-inserts down events for the supplied monitor IDs. Called by stalechecker
-- after FindMarkStaleAndEnqueueAlerts so each marked monitor gets a log row.
INSERT INTO monitor_events (monitor_id, event_type)
SELECT unnest(@monitor_ids::uuid[]), 'down';
