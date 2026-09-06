-- Reverses 000014. Dropping the columns removes the cooldown state entirely;
-- the next heartbeat carrying a service-reported message logs and alerts
-- unthrottled, as it did before this migration.

ALTER TABLE monitors
    DROP COLUMN error_message_suppressed_count,
    DROP COLUMN error_message_last_pinged;
