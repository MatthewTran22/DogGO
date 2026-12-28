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
-- Inserts a single event row. Heartbeat transitions are inserted atomically
-- inside RecordHeartbeat instead; this is called for 'custom' events when the
-- heartbeat body carried a service-reported message/status. service_message and
-- service_status are NULL for every event type except 'custom', and either one
-- may be NULL on a 'custom' row — the caller may send only a message or only a
-- status.
INSERT INTO monitor_events (monitor_id, event_type, service_message, service_status)
VALUES (@monitor_id, @event_type, sqlc.narg('service_message'), sqlc.narg('service_status'));

-- name: BatchInsertDownEvents :exec
-- Bulk-inserts down events for the supplied monitor IDs. Called by stalechecker
-- after FindMarkStaleAndEnqueueAlerts so each marked monitor gets a log row.
INSERT INTO monitor_events (monitor_id, event_type)
SELECT unnest(@monitor_ids::uuid[]), 'down';

-- name: GetMonitorUptimeDays :many
-- Per-day uptime for an accessible monitor over the last `days` days, in the
-- viewer's time zone (`tz`, an IANA name validated by the handler). Built from
-- the down/recovery transitions: a down period runs from a 'down' event to the
-- next down/recovery event, or to now() if the monitor is still down.
-- monitored_seconds counts only time since the monitor's first recorded event
-- (before that there is no data) and never past now(). DogGO's own monitoring
-- gaps are not subtracted: they are rare, short, and a gap never marks a job
-- down. The owner-or-public predicate is repeated here as defense in depth;
-- the handler checks access first so private monitors still get a 404.
-- Transitions are few per monitor (one row per incident), so ordering all of
-- them for LEAD() is cheap; idx_monitor_events_monitor_occurred serves it.
WITH m AS (
    SELECT mon.id
    FROM monitors mon
    WHERE mon.id = sqlc.arg('id')::uuid
      AND (mon.is_public OR mon.user_id = sqlc.narg('viewer_user_id')::uuid)
),
transitions AS (
    SELECT e.event_type, e.occurred_at,
           LEAD(e.occurred_at) OVER (ORDER BY e.occurred_at, e.id) AS next_at
    FROM monitor_events e
    JOIN m ON m.id = e.monitor_id
    WHERE e.event_type IN ('down', 'recovery')
),
down_periods AS MATERIALIZED (
    SELECT occurred_at AS started_at, COALESCE(next_at, now()) AS ended_at
    FROM transitions
    WHERE event_type = 'down'
),
data_start AS (
    SELECT min(e.occurred_at) AS at
    FROM monitor_events e
    JOIN m ON m.id = e.monitor_id
),
days AS (
    SELECT d::date AS day,
           -- GREATEST ignores NULLs, so a monitor with no events yet must map to
           -- 'infinity' (no monitored time), not to the whole day.
           GREATEST(d AT TIME ZONE sqlc.arg('tz')::text, COALESCE(ds.at, 'infinity'::timestamptz)) AS from_at,
           LEAST((d + interval '1 day') AT TIME ZONE sqlc.arg('tz')::text, now()) AS to_at
    FROM data_start ds,
         -- Local midnights as timestamp WITHOUT time zone: with dates as
         -- arguments PostgreSQL would pick the timestamptz overload, i.e. UTC
         -- midnights, and AT TIME ZONE would then convert the wrong way.
         generate_series(
             ((now() AT TIME ZONE sqlc.arg('tz')::text)::date - (sqlc.arg('days')::int - 1))::timestamp,
             (now() AT TIME ZONE sqlc.arg('tz')::text)::date::timestamp,
             interval '1 day'
         ) AS d
)
SELECT days.day::date AS day,
       CASE WHEN days.to_at > days.from_at
            THEN EXTRACT(EPOCH FROM days.to_at - days.from_at)::bigint
            ELSE 0 END::bigint AS monitored_seconds,
       COALESCE((
           SELECT SUM(EXTRACT(EPOCH FROM
                      LEAST(dp.ended_at, days.to_at) - GREATEST(dp.started_at, days.from_at)))
           FROM down_periods dp
           WHERE dp.started_at < days.to_at AND dp.ended_at > days.from_at
       ), 0)::bigint AS down_seconds
FROM days
WHERE EXISTS (SELECT 1 FROM m)
ORDER BY days.day;
