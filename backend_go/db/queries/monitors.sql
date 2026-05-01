-- name: CreateMonitor :one
INSERT INTO monitors (user_id, name, interval_sec, grace_period, notify_email, notify_discord, discord_channel_id, notify_slack, slack_channel_id, slack_workspace_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING *;

-- name: GetMonitorByID :one
SELECT * FROM monitors
WHERE id = $1;

-- name: GetMonitor :one
SELECT * FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: ListMonitorsByUserIDByCreated :many
SELECT m.*, si.team_name AS slack_workspace_name, count(*) OVER() AS total_count
FROM monitors m
LEFT JOIN slack_installations si ON si.user_id = m.user_id AND si.team_id = m.slack_workspace_id
WHERE m.user_id = $1
  AND (@search::text = '' OR m.name ILIKE '%' || @search::text || '%')
ORDER BY m.created_at DESC
LIMIT $2 OFFSET $3;

-- name: ListMonitorsByUserIDByName :many
SELECT m.*, si.team_name AS slack_workspace_name, count(*) OVER() AS total_count
FROM monitors m
LEFT JOIN slack_installations si ON si.user_id = m.user_id AND si.team_id = m.slack_workspace_id
WHERE m.user_id = $1
  AND (@search::text = '' OR m.name ILIKE '%' || @search::text || '%')
ORDER BY m.name ASC, m.created_at DESC
LIMIT $2 OFFSET $3;

-- name: ListMonitorsByUserIDByStatus :many
SELECT m.*, si.team_name AS slack_workspace_name, count(*) OVER() AS total_count
FROM monitors m
LEFT JOIN slack_installations si ON si.user_id = m.user_id AND si.team_id = m.slack_workspace_id
WHERE m.user_id = $1
  AND (@search::text = '' OR m.name ILIKE '%' || @search::text || '%')
ORDER BY CASE m.status WHEN 'down' THEN 0 WHEN 'active' THEN 1 ELSE 2 END, m.created_at DESC
LIMIT $2 OFFSET $3;

-- name: UpdateMonitor :one
UPDATE monitors
SET name = $2, interval_sec = $3, grace_period = $4, notify_email = $5, notify_discord = $6, discord_channel_id = $7, notify_slack = $8, slack_channel_id = $9, slack_workspace_id = $10,
    trigger_at = CASE
        WHEN status = 'active' AND last_ping_at IS NOT NULL
        THEN last_ping_at + make_interval(secs => $3::int + LEAST($3::int * $4::int, 3600))
        ELSE trigger_at
    END
WHERE id = $1 AND user_id = $11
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
    status = CASE WHEN m.status IN ('pending', 'down') THEN 'active' ELSE m.status END,
    trigger_at = now() + make_interval(secs => m.interval_sec + LEAST(m.interval_sec * m.grace_period, 3600))
FROM (SELECT id, status AS previous_status FROM monitors WHERE api_key = @api_key FOR UPDATE) prev
WHERE m.api_key = @api_key AND m.id = prev.id
RETURNING m.id, m.api_key, m.user_id, m.name, m.interval_sec, m.grace_period, m.status, m.last_ping_at, m.created_at, m.notify_email, m.notify_discord, m.discord_channel_id, m.notify_slack, m.slack_channel_id, m.slack_workspace_id, m.trigger_at, prev.previous_status;

-- name: GetUserNotificationInfo :one
-- SYSTEM-ONLY: Called by heartbeat/timer handlers after the monitor has already
-- been authenticated or resolved internally. Do NOT call with user-supplied
-- monitor IDs in user-facing handlers without an ownership check.
SELECT m.name AS monitor_name,
       u.email,
       m.notify_email,
       m.notify_discord,
       m.discord_channel_id,
       up.provider_id AS discord_user_id,
       m.notify_slack,
       m.slack_channel_id,
       si.bot_token AS slack_bot_token
FROM users u
JOIN monitors m ON m.user_id = u.id
LEFT JOIN user_providers up ON up.user_id = u.id AND up.provider = 'discord'
LEFT JOIN slack_installations si ON si.user_id = u.id AND si.team_id = m.slack_workspace_id
WHERE m.id = $1;

-- name: CheckMonitorLimit :one
SELECT u.monitor_limit,
       (SELECT count(*) FROM monitors WHERE user_id = u.id)::int AS monitor_count
FROM users u
WHERE u.id = $1
FOR UPDATE OF u;

-- name: FindMarkStaleAndEnqueueAlerts :many
WITH marked AS (
    UPDATE monitors m
    SET status = 'down'
    FROM (
        SELECT id FROM monitors
        WHERE status = 'active'
          AND trigger_at IS NOT NULL
          AND trigger_at < now()
        FOR UPDATE SKIP LOCKED
        LIMIT @batch_size
    ) stale
    WHERE m.id = stale.id AND m.trigger_at < now()
    RETURNING m.id, m.name
),
enqueued AS (
    INSERT INTO alert_queue (monitor_id, alert_type)
    SELECT id, 'down' FROM marked
)
SELECT id, name FROM marked;

-- name: GetMonitorUsage :one
SELECT u.monitor_limit,
       (SELECT count(*) FROM monitors WHERE user_id = u.id)::int AS monitor_count
FROM users u
WHERE u.id = $1;
