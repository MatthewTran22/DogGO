-- Healthy non-key checkpoint updates may coexist with gate readers. Recovery
-- still takes FOR UPDATE, which excludes these readers until reconciliation
-- commits. Keep this lock for the entire caller transaction.
CREATE OR REPLACE FUNCTION monitoring_is_ready() RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE r monitoring_runtime%ROWTYPE;
BEGIN
    SELECT * INTO r FROM monitoring_runtime WHERE singleton FOR KEY SHARE;
    RETURN COALESCE(r.ready
        AND r.database_started_at = pg_postmaster_start_time()
        AND r.last_seen_at > clock_timestamp() - interval '15 seconds'
        AND EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory'
            AND pid = r.owner_pid AND classid = 0 AND objid = 87023145
            AND objsubid = 1 AND granted), false);
END;
$$;
