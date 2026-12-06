-- Slack alerts were removed. A monitor that alerted only through Slack would
-- now have no channel and its alerts would complete silently, so send those
-- by email instead. Only flips flags; the Slack columns stay until they are
-- dropped in a later migration.
UPDATE monitors
SET notify_email = true
WHERE notify_slack AND NOT notify_email AND NOT notify_discord;
