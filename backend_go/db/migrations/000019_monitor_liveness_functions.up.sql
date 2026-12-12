-- Monitor liveness rules, in one place (docs/adr/0001). Pure: every input,
-- including the current time, is an argument; callers pass now().

-- A moment that is NULL until the monitor has a heartbeat. A named type so
-- sqlc maps these results to a nullable Go timestamp (sqlc.yaml).
DO $$ BEGIN
    CREATE DOMAIN liveness_time AS timestamptz;
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- Due: the interval has elapsed since the last heartbeat.
CREATE OR REPLACE FUNCTION monitor_due_at(last_ping_at timestamptz, interval_sec integer)
RETURNS liveness_time LANGUAGE sql STABLE AS $$
    SELECT last_ping_at + make_interval(secs => interval_sec::bigint)
$$;

-- Grace end: due plus the grace period, capped at one hour. Stored as
-- monitors.trigger_at. bigint because interval * grace can overflow integer
-- before the cap applies.
CREATE OR REPLACE FUNCTION monitor_grace_end(last_ping_at timestamptz, interval_sec integer, grace_period integer)
RETURNS liveness_time LANGUAGE sql STABLE AS $$
    SELECT last_ping_at + make_interval(secs => interval_sec::bigint + LEAST(interval_sec::bigint * grace_period, 3600))
$$;

-- Deadline: when the monitor becomes Down without a heartbeat. After a
-- monitoring gap it gets 24 minutes from the gap's end to send a fresh one.
CREATE OR REPLACE FUNCTION monitor_deadline(grace_end timestamptz, gap_ended_at timestamptz)
RETURNS liveness_time LANGUAGE sql STABLE AS $$
    SELECT CASE WHEN gap_ended_at IS NOT NULL
        THEN GREATEST(grace_end, gap_ended_at) + interval '24 minutes'
        ELSE grace_end END
$$;

-- Effective status: the stored status, except an active monitor whose grace
-- ended during an unresolved monitoring gap is unknown.
CREATE OR REPLACE FUNCTION monitor_effective_status(status text, grace_end timestamptz, gap_started_at timestamptz, at timestamptz)
RETURNS text LANGUAGE sql STABLE AS $$
    SELECT CASE WHEN status = 'active' AND gap_started_at IS NOT NULL AND grace_end <= at
        THEN 'unknown' ELSE status END
$$;

-- Every read and the create/update writes go through this view, so the
-- liveness projection is written once. Single-table and simple, so it stays
-- insertable/updatable. Its m.* is expanded when the view is created: a
-- migration that adds a column to monitors must recreate this view.
CREATE VIEW monitors_live AS
SELECT m.*,
       monitor_due_at(m.last_ping_at, m.interval_sec) AS due_at,
       monitor_deadline(m.trigger_at, m.monitoring_gap_ended_at) AS deadline_at,
       monitor_effective_status(m.status, m.trigger_at, m.monitoring_gap_started_at, now()) AS effective_status
FROM monitors m;
