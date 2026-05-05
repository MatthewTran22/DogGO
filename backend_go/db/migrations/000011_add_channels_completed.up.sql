-- Track which notification channels have already been sent for this alert.
-- On retry, already-completed channels are skipped to prevent duplicate notifications.
-- Stored as comma-separated channel names (e.g. "email,discord").
ALTER TABLE alert_queue ADD COLUMN channels_completed TEXT NOT NULL DEFAULT '';
