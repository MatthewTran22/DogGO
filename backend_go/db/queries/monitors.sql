-- name: CreateMonitor :one
INSERT INTO monitors (user_id, name, interval_sec, grace_period)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetMonitorByID :one
SELECT * FROM monitors
WHERE id = $1;

-- name: GetMonitor :one
SELECT * FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: GetMonitorByAPIKey :one
SELECT * FROM monitors
WHERE api_key = $1;

-- name: ListMonitorsByUserID :many
SELECT *, count(*) OVER() AS total_count FROM monitors
WHERE user_id = $1
ORDER BY created_at DESC
LIMIT $2 OFFSET $3;

-- name: UpdateMonitor :one
UPDATE monitors
SET name = $2, interval_sec = $3, grace_period = $4
WHERE id = $1 AND user_id = $5
RETURNING *;

-- name: DeleteMonitor :execresult
DELETE FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: RotateAPIKey :one
UPDATE monitors
SET api_key = gen_random_uuid()
WHERE id = $1 AND user_id = $2
RETURNING api_key;

-- name: RecordHeartbeat :one
UPDATE monitors
SET last_ping_at = now(),
    status = CASE WHEN status IN ('pending', 'down') THEN 'active' ELSE status END
WHERE api_key = $1
RETURNING *;

-- name: GetStaleActiveMonitors :many
SELECT * FROM monitors
WHERE status = 'active'
  AND last_ping_at < now() - (interval_sec * grace_period * INTERVAL '1 second');

-- name: UpdateMonitorStatus :exec
UPDATE monitors
SET status = $2
WHERE id = $1
  AND (last_ping_at IS NULL OR last_ping_at <= $3);
