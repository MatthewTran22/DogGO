-- Refuse destructive rollback while new event/alert types remain: archive or
-- migrate those records explicitly before restoring the older constraints.
ALTER TABLE alert_history DROP CONSTRAINT alert_history_alert_type_check;
ALTER TABLE alert_history ADD CONSTRAINT alert_history_alert_type_check CHECK (alert_type IN ('down','recovery'));
ALTER TABLE alert_queue DROP CONSTRAINT alert_queue_alert_type_check;
ALTER TABLE alert_queue ADD CONSTRAINT alert_queue_alert_type_check CHECK (alert_type IN ('down','recovery'));
ALTER TABLE monitor_events DROP CONSTRAINT monitor_events_event_type_check;
ALTER TABLE monitor_events ADD CONSTRAINT monitor_events_event_type_check CHECK (event_type IN ('first_ping','down','recovery'));
DROP FUNCTION monitoring_require_ready();
DROP FUNCTION monitoring_is_ready();
ALTER TABLE monitors DROP COLUMN monitoring_gap_started_at, DROP COLUMN monitoring_gap_ended_at;
DROP TABLE monitoring_gaps;
DROP TABLE monitoring_runtime;
