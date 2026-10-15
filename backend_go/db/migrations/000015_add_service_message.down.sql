-- Reverses 000015. The 'custom' rows are deleted before the CHECK constraints
-- are narrowed back — re-adding a constraint that existing rows violate would
-- abort the migration, and a 'custom' row is meaningless once the service_*
-- columns it carried are gone.

DELETE FROM monitor_events WHERE event_type = 'custom';
DELETE FROM alert_queue    WHERE alert_type = 'custom';
DELETE FROM alert_history  WHERE alert_type = 'custom';

ALTER TABLE monitor_events
    DROP CONSTRAINT monitor_events_event_type_check;

ALTER TABLE monitor_events
    ADD CONSTRAINT monitor_events_event_type_check
    CHECK (event_type IN ('first_ping', 'down', 'recovery', 'monitoring_gap', 'monitoring_resumed'));

ALTER TABLE monitor_events
    DROP COLUMN service_message,
    DROP COLUMN service_status;

ALTER TABLE alert_queue
    DROP CONSTRAINT alert_queue_alert_type_check;

ALTER TABLE alert_queue
    ADD CONSTRAINT alert_queue_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap'));

ALTER TABLE alert_queue
    DROP COLUMN service_message,
    DROP COLUMN service_status;

ALTER TABLE alert_history
    DROP CONSTRAINT alert_history_alert_type_check;

ALTER TABLE alert_history
    ADD CONSTRAINT alert_history_alert_type_check
    CHECK (alert_type IN ('down', 'recovery', 'monitoring_gap'));

ALTER TABLE alert_history
    DROP COLUMN service_message,
    DROP COLUMN service_status;
