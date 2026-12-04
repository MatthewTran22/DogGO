-- name: LinkProvider :exec
INSERT INTO user_providers (user_id, provider, provider_id)
VALUES ($1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: FindUserByProvider :one
SELECT users.* FROM users
JOIN user_providers ON users.id = user_providers.user_id
WHERE user_providers.provider = $1
  AND user_providers.provider_id = $2;

-- name: GetProvidersByUserID :many
SELECT provider, provider_id FROM user_providers
WHERE user_id = $1;

-- name: GetDiscordTokens :one
SELECT access_token, refresh_token FROM user_providers
WHERE user_id = $1 AND provider = 'discord';

-- name: GetProviderTokens :one
-- This query introduces technical debt because both GetDiscordTokens and the query below may retrieve Discord tokens. Please create a PR to address this in the future
SELECT access_token, refresh_token FROM user_providers
WHERE user_id = $1 AND provider = $2;

-- name: UpdateProviderTokens :exec
UPDATE user_providers
SET access_token = $3, refresh_token = $4
WHERE user_id = $1 AND provider = $2;

-- name: UnlinkProvider :execresult
-- Callers must run LockUser first, as a separate statement in the same
-- transaction: otherwise two concurrent unlinks each see the other's row in
-- their snapshot and can remove the user's last two providers.
DELETE FROM user_providers up
WHERE up.user_id = $1 AND up.provider = $2
  AND (SELECT COUNT(*) FROM user_providers up2 WHERE up2.user_id = $1) > 1;

