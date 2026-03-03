-- name: CreateMonitor :one
INSERT INTO monitors (user_id, name, interval_sec, grace_period, notify_email)
VALUES ($1, $2, $3, $4, $5)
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

-- name: ListMonitorsByUserIDByCreated :many
SELECT *, count(*) OVER() AS total_count FROM monitors
WHERE user_id = $1
  AND (@search::text = '' OR name ILIKE '%' || @search::text || '%')
ORDER BY created_at DESC
LIMIT $2 OFFSET $3;

-- name: ListMonitorsByUserIDByName :many
SELECT *, count(*) OVER() AS total_count FROM monitors
WHERE user_id = $1
  AND (@search::text = '' OR name ILIKE '%' || @search::text || '%')
ORDER BY name ASC, created_at DESC
LIMIT $2 OFFSET $3;

-- name: ListMonitorsByUserIDByStatus :many
SELECT *, count(*) OVER() AS total_count FROM monitors
WHERE user_id = $1
  AND (@search::text = '' OR name ILIKE '%' || @search::text || '%')
ORDER BY CASE status WHEN 'down' THEN 0 WHEN 'active' THEN 1 ELSE 2 END, created_at DESC
LIMIT $2 OFFSET $3;

-- name: UpdateMonitor :one
UPDATE monitors
SET name = $2, interval_sec = $3, grace_period = $4, notify_email = $5
WHERE id = $1 AND user_id = $6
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
UPDATE monitors m
SET last_ping_at = now(),
    status = CASE WHEN m.status IN ('pending', 'down') THEN 'active' ELSE m.status END
FROM (SELECT id, status AS previous_status FROM monitors WHERE api_key = @api_key FOR UPDATE) prev
WHERE m.api_key = @api_key AND m.id = prev.id
RETURNING m.id, m.api_key, m.user_id, m.name, m.interval_sec, m.grace_period, m.status, m.last_ping_at, m.created_at, m.notify_email, prev.previous_status;

-- name: GetActiveMonitorsWithPing :many
SELECT * FROM monitors
WHERE status = 'active'
  AND last_ping_at IS NOT NULL;

-- name: GetUserEmailByMonitorID :one
SELECT u.email FROM users u
JOIN monitors m ON m.user_id = u.id
WHERE m.id = $1;

-- name: UpdateMonitorStatus :exec
UPDATE monitors
SET status = $2
WHERE id = $1
  AND (last_ping_at IS NULL OR last_ping_at <= $3);

-- name: CheckMonitorLimit :one
SELECT u.monitor_limit,
       (SELECT count(*) FROM monitors WHERE user_id = u.id)::int AS monitor_count
FROM users u
WHERE u.id = $1
FOR UPDATE OF u;

-- name: GetMonitorUsage :one
SELECT u.monitor_limit,
       (SELECT count(*) FROM monitors WHERE user_id = u.id)::int AS monitor_count
FROM users u
WHERE u.id = $1;
