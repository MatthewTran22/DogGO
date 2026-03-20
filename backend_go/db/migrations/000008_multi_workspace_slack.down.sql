-- Restore Slack entries in user_providers (best-effort -- picks first installation per user)
INSERT INTO user_providers (user_id, provider, provider_id, access_token)
SELECT DISTINCT ON (user_id) user_id, 'slack', team_id, bot_token
FROM slack_installations
ORDER BY user_id, created_at ASC
ON CONFLICT DO NOTHING;

ALTER TABLE monitors DROP COLUMN slack_workspace_id;
DROP TABLE slack_installations;
