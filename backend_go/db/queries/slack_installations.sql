-- name: ListSlackInstallations :many
SELECT id, team_id, team_name, created_at
FROM slack_installations
WHERE user_id = $1
ORDER BY created_at ASC;

-- name: GetSlackInstallationToken :one
SELECT bot_token
FROM slack_installations
WHERE user_id = $1 AND team_id = $2;

-- name: UpsertSlackInstallation :exec
INSERT INTO slack_installations (user_id, team_id, team_name, bot_token)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, team_id)
DO UPDATE SET team_name = EXCLUDED.team_name, bot_token = EXCLUDED.bot_token;

-- name: DeleteSlackInstallation :execresult
DELETE FROM slack_installations
WHERE user_id = $1 AND team_id = $2;
