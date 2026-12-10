-- Alert delivery state machine: record each channel's latest delivery outcome.
--
-- channel_results is a JSON object mapping channel name to the outcome of the
-- latest attempt on that channel: "sent", "transient", "permanent" or
-- "unavailable" (sqlc.ChannelOutcome; see cmd/alertworker/delivery.go).
-- Channels whose outcome is final (anything but "transient") are skipped on
-- later attempts.
--
-- The column type is a domain over jsonb so sqlc can map it, and every query
-- parameter cast to it, to one Go type (sqlc.ChannelResults) without claiming
-- every future jsonb column. The CHECK keeps it an object whose values are
-- all one of the four outcome strings (mirrors the sqlc.ChannelOutcome*
-- constants; CHECK forbids subqueries, so it uses a jsonpath). strict mode
-- matters: lax mode unwraps arrays, so {"email": ["sent"]} would pass.
CREATE DOMAIN channel_results AS jsonb
    CHECK (
        jsonb_typeof(VALUE) = 'object'
        AND NOT (VALUE @? 'strict $.* ? (@.type() != "string" || (@ != "sent" && @ != "transient" && @ != "permanent" && @ != "unavailable"))')
    );

ALTER TABLE alert_queue
    ADD COLUMN channel_results channel_results NOT NULL DEFAULT '{}';

ALTER TABLE alert_history
    ADD COLUMN channel_results channel_results NOT NULL DEFAULT '{}';

-- Backfill: every channel an older worker listed in channels_completed was
-- sent. channels_completed itself stays (and new workers keep writing the sent
-- channels to it) so a deploy rollback, which swaps images but never runs down
-- migrations, leaves older workers able to skip already-sent channels.
-- Dropping channels_completed is tracked in a follow-up issue.
UPDATE alert_queue
SET channel_results = (
    SELECT COALESCE(jsonb_object_agg(ch, 'sent'::text), '{}'::jsonb)
    FROM unnest(string_to_array(channels_completed, ',')) AS ch
    WHERE ch <> ''
)
WHERE channels_completed <> '';

-- alert_queue only ever holds in-flight alerts; terminal alerts live in
-- alert_history. Move any stray terminal rows first (there should be none) so
-- narrowing the CHECK below cannot fail on deploy.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE status IN ('completed', 'failed')
    RETURNING id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status, channel_results
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status, channel_results)
SELECT id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, COALESCE(processed_at, now()), service_message, service_status, channel_results
FROM moved;

-- Inline CHECK from 000009, Postgres-named <table>_<column>_check. Dropped
-- without IF EXISTS so a name mismatch fails loudly instead of leaving the
-- wide constraint in place.
ALTER TABLE alert_queue DROP CONSTRAINT alert_queue_status_check;
ALTER TABLE alert_queue
    ADD CONSTRAINT alert_queue_status_check CHECK (status IN ('pending', 'processing'));
