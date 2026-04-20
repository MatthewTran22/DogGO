-- name: CheckAndIncrementRateLimit :one
-- Upserts the current 1-minute window bucket for the hashed key and returns
-- the updated count. Caller checks count > limit to decide 429 vs forward.
INSERT INTO rate_limits (key_hash, window_start, request_count)
VALUES ($1, date_trunc('minute', now()), 1)
ON CONFLICT (key_hash, window_start)
DO UPDATE SET request_count = rate_limits.request_count + 1
RETURNING request_count;

-- name: CleanupOldRateLimits :execresult
-- Removes windows older than the retention period (called periodically).
DELETE FROM rate_limits
WHERE window_start < now() - interval '5 minutes';
