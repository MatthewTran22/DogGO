-- New table for per-workspace Slack installations
CREATE TABLE slack_installations (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    team_id    TEXT NOT NULL,
    team_name  TEXT NOT NULL DEFAULT '',
    bot_token  TEXT NOT NULL,  -- encrypted (AES-256-GCM)
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, team_id)
);

-- Migrate existing Slack data from user_providers
INSERT INTO slack_installations (user_id, team_id, bot_token)
SELECT user_id, provider_id, access_token
FROM user_providers
WHERE provider = 'slack' AND access_token IS NOT NULL;

-- Add workspace reference to monitors
ALTER TABLE monitors ADD COLUMN slack_workspace_id TEXT;

-- Backfill: set workspace ID for monitors that already have Slack enabled
UPDATE monitors m
SET slack_workspace_id = up.provider_id
FROM user_providers up
WHERE up.user_id = m.user_id AND up.provider = 'slack'
  AND m.notify_slack = true;

-- Clean up old Slack entries from user_providers
DELETE FROM user_providers WHERE provider = 'slack';
