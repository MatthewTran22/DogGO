-- name: ListMonitorEvents :many
-- Returns events for a monitor newest-first, with optional cursor pagination.
-- Joins monitors to enforce ownership at the query level (defense-in-depth):
-- the row only returns if the monitor exists AND belongs to the requesting user.
SELECT e.id, e.event_type, e.occurred_at
FROM monitor_events e
JOIN monitors m ON m.id = e.monitor_id
WHERE e.monitor_id = $1
  AND m.user_id = $2
  AND (sqlc.narg('before')::timestamptz IS NULL OR e.occurred_at < sqlc.narg('before'))
ORDER BY e.occurred_at DESC
LIMIT $3;

-- name: InsertMonitorEvent :exec
-- Inserts a single event row. Called by the heartbeat handler after a
-- successful state transition (pending→active = first_ping; down→active = recovery).
INSERT INTO monitor_events (monitor_id, event_type)
VALUES ($1, $2);

-- name: BatchInsertDownEvents :exec
-- Bulk-inserts down events for the supplied monitor IDs. Called by stalechecker
-- after FindMarkStaleAndEnqueueAlerts so each marked monitor gets a log row.
INSERT INTO monitor_events (monitor_id, event_type)
SELECT unnest(@monitor_ids::uuid[]), 'down';
