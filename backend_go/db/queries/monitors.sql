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

-- name: GetMonitorPage :one
-- Resolves the unified monitor page for an optional viewer. Owners can always
-- read their monitor; anonymous and non-owner viewers can read it only when
-- public access is enabled. The same no-row result is used for private and
-- nonexistent UUIDs so callers do not leak monitor existence.
-- interval_sec and grace_period let the page show the countdown to the next
-- expected ping; they are schedule, not credentials or notification config.
SELECT m.id, m.name, m.status, m.last_ping_at, m.trigger_at,
       m.interval_sec, m.grace_period,
       m.monitoring_gap_started_at, m.monitoring_gap_ended_at,
       outage.started_at AS outage_started_at, outage.ended_at AS outage_ended_at,
       now()::timestamptz AS observed_at,
       (sqlc.narg('viewer_user_id')::uuid IS NOT NULL
        AND m.user_id = sqlc.narg('viewer_user_id')::uuid) AS is_owner
FROM monitors m
-- Joined as a table (not a subquery) so sqlc knows the outage columns can be
-- NULL: the latest gap, only if it ended within the last 24 hours.
LEFT JOIN monitoring_gaps outage
    ON outage.id = (SELECT id FROM monitoring_gaps ORDER BY id DESC LIMIT 1)
   AND outage.ended_at > now() - interval '24 hours'
WHERE m.id = @id
  AND (
    m.is_public
    OR m.user_id = sqlc.narg('viewer_user_id')::uuid
  );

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
-- Deadline math is done in bigint: interval_sec * grace_period can exceed the
-- 32-bit INTEGER range before LEAST applies the 1-hour cap.
UPDATE monitors
SET name = $2, interval_sec = $3, grace_period = $4, notify_email = $5, notify_discord = $6, discord_channel_id = $7, notify_slack = $8, slack_channel_id = $9, slack_workspace_id = $10,
    trigger_at = CASE
        WHEN status = 'active' AND last_ping_at IS NOT NULL
        THEN last_ping_at + make_interval(secs => $3::int::bigint + LEAST($3::int::bigint * $4::int::bigint, 3600))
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

-- name: GetPublicAccessSettings :one
-- Owner-only lookup for the sharing control shown on the monitor page.
SELECT is_public
FROM monitors
WHERE id = $1 AND user_id = $2;

-- name: SetPublicAccess :one
-- Owner-only mutation. The stable public URL uses the monitor primary key;
-- disabling access does not change any identifier or heartbeat credential.
UPDATE monitors
SET is_public = @is_public
WHERE id = @id AND user_id = @user_id
RETURNING is_public;

-- name: GetMonitorStatusByAPIKey :one
SELECT status FROM monitors
WHERE api_key = @api_key;

-- name: RecordHeartbeat :one
WITH previous AS (
    SELECT locked.id, locked.status AS previous_status,
           locked.monitoring_gap_ended_at AS previous_gap_end
    FROM monitors AS locked
    -- No readiness gate: heartbeats touch only their own monitor row. Recovery locks
    -- every monitor row before reconciling, so a ping either commits before it or
    -- waits for it on this row lock.
    WHERE locked.api_key = @api_key
    FOR UPDATE
),
updated AS (
    UPDATE monitors m
    SET last_ping_at = GREATEST(m.last_ping_at, sqlc.arg(heartbeat_at)::timestamptz),
        monitoring_gap_started_at = CASE WHEN sqlc.arg(heartbeat_at)::timestamptz >= m.monitoring_gap_ended_at THEN NULL ELSE m.monitoring_gap_started_at END,
        monitoring_gap_ended_at = CASE WHEN sqlc.arg(heartbeat_at)::timestamptz >= m.monitoring_gap_ended_at THEN NULL ELSE m.monitoring_gap_ended_at END,
        status = CASE WHEN m.status IN ('pending', 'down') AND (m.last_ping_at IS NULL OR sqlc.arg(heartbeat_at)::timestamptz > m.last_ping_at)
            AND (m.monitoring_gap_ended_at IS NULL OR sqlc.arg(heartbeat_at)::timestamptz >= m.monitoring_gap_ended_at) THEN 'active' ELSE m.status END,
        trigger_at = GREATEST(m.last_ping_at, sqlc.arg(heartbeat_at)::timestamptz) + make_interval(secs => m.interval_sec::bigint + LEAST(m.interval_sec::bigint * m.grace_period, 3600))
    FROM previous
    WHERE m.id = previous.id
    RETURNING m.id, m.api_key, m.user_id, m.name, m.interval_sec, m.grace_period,
              m.status, m.last_ping_at, m.created_at, m.notify_email,
              m.notify_discord, m.discord_channel_id, m.notify_slack,
              m.slack_channel_id, m.slack_workspace_id, m.trigger_at,
              previous.previous_status, previous.previous_gap_end
),
enqueued AS (
    INSERT INTO alert_queue (monitor_id, alert_type)
    SELECT id, 'recovery'
    FROM updated
    WHERE previous_status = 'down' AND status = 'active'
    RETURNING monitor_id
), transition_events AS (
    -- Commit state-transition history with the heartbeat and recovery alert.
    INSERT INTO monitor_events(monitor_id, event_type, occurred_at)
    SELECT id, CASE previous_status WHEN 'pending' THEN 'first_ping' ELSE 'recovery' END,
           sqlc.arg(heartbeat_at)::timestamptz
    FROM updated
    WHERE previous_status IN ('pending', 'down') AND status = 'active'
), resumed AS (
    INSERT INTO monitor_events(monitor_id,event_type,occurred_at)
    SELECT id,'monitoring_resumed',sqlc.arg(heartbeat_at)::timestamptz FROM updated
    WHERE previous_gap_end IS NOT NULL AND sqlc.arg(heartbeat_at)::timestamptz >= previous_gap_end
)
SELECT updated.id, updated.api_key, updated.user_id, updated.name,
       updated.interval_sec, updated.grace_period, updated.status,
       updated.last_ping_at, updated.created_at, updated.notify_email,
       updated.notify_discord, updated.discord_channel_id, updated.notify_slack,
       updated.slack_channel_id, updated.slack_workspace_id, updated.trigger_at,
       updated.previous_status
FROM updated
LEFT JOIN enqueued ON enqueued.monitor_id = updated.id;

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
-- Callers must run LockUser first, as a separate statement in the same
-- transaction, so concurrent creates cannot both see a count under the limit.
SELECT u.monitor_limit,
       (SELECT count(*) FROM monitors WHERE user_id = u.id)::int AS monitor_count
FROM users u
WHERE u.id = $1;

-- name: FindMarkStaleAndEnqueueAlerts :many
WITH marked AS (
    UPDATE monitors m
    SET status = 'down'
    FROM (
        SELECT id FROM monitors
        WHERE status = 'active'
          AND monitoring_is_ready()
          -- Unknown starts once both recovery and the original deadline have passed.
          -- Allow 24 minutes for a fresh ping without changing heartbeat evidence.
          AND CASE WHEN monitoring_gap_ended_at IS NOT NULL
              THEN GREATEST(trigger_at, monitoring_gap_ended_at) + interval '24 minutes'
              ELSE trigger_at END <= now()
        FOR UPDATE SKIP LOCKED
        LIMIT @batch_size
    ) stale
    WHERE m.id = stale.id AND m.status = 'active'
      AND CASE WHEN m.monitoring_gap_ended_at IS NOT NULL
          THEN GREATEST(m.trigger_at, m.monitoring_gap_ended_at) + interval '24 minutes'
          ELSE m.trigger_at END <= now()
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
