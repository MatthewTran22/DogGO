ALTER TABLE monitors ADD COLUMN notify_slack BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE monitors ADD COLUMN slack_channel_id TEXT;
