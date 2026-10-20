-- Optional service-reported message/status carried on a heartbeat.
-- The monitored service may include a free-text message and status in the
-- heartbeat body to report a soft failure (e.g. "db pool exhausted") without
-- going fully down. WatchEmGo never validates the content — it only stores and
-- forwards it, so both columns are unconstrained free text.
--
-- 'custom' is the single canonical event/alert type for these. The caller's own
-- status string lives in service_status so arbitrary values never reach the
-- CHECK-constrained type columns. Named service_* rather than message/status
-- because alert_queue and alert_history already have a `status` column (the
-- dispatch state) and an `error_detail` column (watchemgo's own failure text) —
-- the service_ prefix keeps "what the user's service reported" unambiguous.
--
-- The CHECKs on these tables (inline in 000009/000010/000012, re-added by 000014)
-- carry the Postgres-assigned names <table>_<column>_check. Dropped without IF EXISTS: if a name doesn't
-- match, the migration should fail loudly rather than silently leave a
-- constraint in place that would reject every 'custom' row.

ALTER TABLE monitor_events
    ADD COLUMN service_message TEXT,
    ADD COLUMN service_status  TEXT;

ALTER TABLE monitor_events
    DROP CONSTRAINT monitor_events_event_type_check;

ALTER TABLE monitor_events
    ADD CONSTRAINT monitor_events_event_type_check
    CHECK (event_type IN ('first_ping', 'down', 'recovery', 'monitoring_gap', 'monitoring_resumed', 'custom'));

ALTER TABLE alert_queue
    ADD COLUMN service_message TEXT,
    ADD COLUMN service_status  TEXT;

ALTER TABLE alert_queue
    DROP CONSTRAINT alert_queue_alert_type_check;

ALTER TABLE alert_queue
    ADD CONSTRAINT alert_queue_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap', 'custom'));

ALTER TABLE alert_history
    ADD COLUMN service_message TEXT,
    ADD COLUMN service_status  TEXT;

ALTER TABLE alert_history
    DROP CONSTRAINT alert_history_alert_type_check;

ALTER TABLE alert_history
    ADD CONSTRAINT alert_history_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap', 'custom'));
