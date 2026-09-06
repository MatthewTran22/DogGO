-- Rate limit for service-reported 'custom' events/alerts (Option C from
-- docs/heartbeat-service-message-plan.md, open question 1; designed in
-- docs/error-message-rate-limit-plan.md).
--
-- A service may attach a message/status to every heartbeat, which without a
-- throttle writes a monitor_events row and enqueues an alert every single ping.
-- error_message_last_pinged records when a 'custom' report was last actually
-- logged; the heartbeat handler claims a fresh 5-minute window against it.
--
-- Reports arriving inside the window are not silently dropped: they increment
-- error_message_suppressed_count, which the monitor's page renders as "N
-- similar reports since <error_message_last_pinged>". The count resets to 0
-- whenever a new report is actually logged.
--
-- No index: both columns are only ever read/written by monitors.id (the primary
-- key), unlike trigger_at which the stale checker scans across all rows.

ALTER TABLE monitors
    ADD COLUMN error_message_last_pinged       TIMESTAMPTZ,
    ADD COLUMN error_message_suppressed_count  INTEGER NOT NULL DEFAULT 0;
