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

-- name: TryClaimErrorMessageSlot :one
-- Enforces the 5-minute per-monitor cooldown on service-reported 'custom'
-- events/alerts. Called only when a heartbeat actually carries a message or
-- status, so ordinary heartbeats never pay for it.
--
-- claimed = true  → the window was free (never claimed, or last claim is older
--                   than 5 minutes). The window resets to now(), the suppressed
--                   count resets to 0, and the caller logs the event + enqueues
--                   the alert.
-- claimed = false → still inside the cooldown. The window is left untouched and
--                   suppressed_count increments; the caller skips the event and
--                   the alert. The report is not lost — the count is surfaced on
--                   the monitor's page as "N similar reports since <window>".
--
-- The FROM (subquery ... FOR UPDATE) captures the PRE-update values so claimable
-- is usable in RETURNING; reading error_message_last_pinged there directly would
-- see the value this same statement just wrote (see gotchas.md, "CTE refs in
-- RETURNING are NULL"). FOR UPDATE serializes concurrent heartbeats for the same
-- monitor, so only one of them can claim a given window.
--
-- The 5-minute window is a literal here and nowhere else — same convention as
-- the 3600-second grace cap in RecordHeartbeat above.
UPDATE monitors m
SET error_message_last_pinged = CASE WHEN prev.claimable THEN now() ELSE prev.error_message_last_pinged END,
    error_message_suppressed_count = CASE WHEN prev.claimable THEN 0 ELSE prev.error_message_suppressed_count + 1 END
FROM (
    SELECT p.id,
           p.error_message_last_pinged,
           p.error_message_suppressed_count,
           (p.error_message_last_pinged IS NULL OR p.error_message_last_pinged < now() - interval '5 minutes') AS claimable
    FROM monitors p
    WHERE p.id = @monitor_id
    FOR UPDATE
) prev
WHERE m.id = prev.id
RETURNING prev.claimable AS claimed, m.error_message_suppressed_count AS suppressed_count;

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
