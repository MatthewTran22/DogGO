-- name: CreateMonitor :one
INSERT INTO monitors (user_id, name, interval_sec, grace_period)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetMonitorByID :one
SELECT * FROM monitors
WHERE id = $1;

-- name: GetMonitorByAPIKey :one
SELECT * FROM monitors
WHERE api_key = $1;

-- name: ListMonitorsByUserID :many
SELECT * FROM monitors
WHERE user_id = $1
ORDER BY created_at DESC;

-- name: UpdateMonitor :one
UPDATE monitors
SET name = $2, interval_sec = $3, grace_period = $4
WHERE id = $1
RETURNING *;

-- name: DeleteMonitor :exec
DELETE FROM monitors
WHERE id = $1;

-- name: RotateAPIKey :one
UPDATE monitors
SET api_key = gen_random_uuid()
WHERE id = $1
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
WHERE id = $1;
