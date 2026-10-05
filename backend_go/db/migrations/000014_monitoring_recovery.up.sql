-- API coverage checkpoint, separate from monitor evidence. A database restart
-- invalidates readiness even if the last checkpoint is only milliseconds old.
CREATE TABLE monitoring_runtime (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    owner_pid INTEGER NOT NULL,
    database_started_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    ready BOOLEAN NOT NULL DEFAULT false
);
CREATE TABLE monitoring_gaps (
    id BIGSERIAL PRIMARY KEY,
    started_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ NOT NULL CHECK (ended_at >= started_at)
);
ALTER TABLE monitors ADD COLUMN monitoring_gap_started_at TIMESTAMPTZ;
ALTER TABLE monitors ADD COLUMN monitoring_gap_ended_at TIMESTAMPTZ;
ALTER TABLE monitors ADD CONSTRAINT monitors_gap_bounds CHECK (
    (monitoring_gap_started_at IS NULL AND monitoring_gap_ended_at IS NULL) OR
    (monitoring_gap_started_at IS NOT NULL AND monitoring_gap_ended_at IS NOT NULL
     AND monitoring_gap_ended_at >= monitoring_gap_started_at)
);
ALTER TABLE monitor_events DROP CONSTRAINT monitor_events_event_type_check;
ALTER TABLE monitor_events ADD CONSTRAINT monitor_events_event_type_check
    CHECK (event_type IN ('first_ping', 'down', 'recovery', 'monitoring_gap', 'monitoring_resumed'));
ALTER TABLE alert_queue DROP CONSTRAINT alert_queue_alert_type_check;
ALTER TABLE alert_queue ADD CONSTRAINT alert_queue_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap'));
ALTER TABLE alert_history DROP CONSTRAINT alert_history_alert_type_check;
ALTER TABLE alert_history ADD CONSTRAINT alert_history_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap'));

-- The shared row lock serializes each query with recovery/checkpoint commits.
-- The dedicated session lock proves the API owner is still connected. Lease
-- expiry also stops workers if the API process is hung with a live connection.
CREATE FUNCTION monitoring_is_ready() RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE r monitoring_runtime%ROWTYPE;
BEGIN
    SELECT * INTO r FROM monitoring_runtime WHERE singleton FOR SHARE;
    RETURN COALESCE(r.ready
        AND r.database_started_at = pg_postmaster_start_time()
        AND r.last_seen_at > clock_timestamp() - interval '15 seconds'
        AND EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory'
            AND pid = r.owner_pid AND classid = 0 AND objid = 87023145
            AND objsubid = 1 AND granted), false);
END;
$$;

CREATE FUNCTION monitoring_require_ready() RETURNS BOOLEAN LANGUAGE plpgsql AS $$
BEGIN
    IF NOT monitoring_is_ready() THEN
        RAISE EXCEPTION 'monitoring recovery is not ready' USING ERRCODE = '55000';
    END IF;
    RETURN true;
END;
$$;
