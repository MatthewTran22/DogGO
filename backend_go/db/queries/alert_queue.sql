-- name: EnqueueAlert :one
-- service_message and service_status are NULL for 'down' and 'recovery' alerts.
-- They carry the service-reported text on 'custom' alerts, where either one may
-- still be NULL — the caller may send only a message or only a status.
INSERT INTO alert_queue (monitor_id, alert_type, service_message, service_status)
VALUES (@monitor_id, @alert_type, sqlc.narg('service_message'), sqlc.narg('service_status'))
RETURNING *;

-- name: DequeueAlerts :many
UPDATE alert_queue
SET status = 'processing',
    processed_at = now()
WHERE id IN (
    SELECT id FROM alert_queue
    WHERE status = 'pending' AND monitoring_is_ready()
    ORDER BY created_at ASC
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: CompleteAlert :execrows
-- Move a completed alert from alert_queue to alert_history.
-- service_message/service_status ride along so a 'custom' alert's reported text
-- survives archival — the columns are enumerated, not SELECT *, so a new column
-- must be added here or it is silently dropped on the move to history.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE alert_queue.id = $1
    RETURNING alert_queue.id, alert_queue.monitor_id, alert_queue.alert_type, alert_queue.retry_count, alert_queue.max_retries, alert_queue.error_detail, alert_queue.created_at, alert_queue.service_message, alert_queue.service_status
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status)
SELECT moved.id, moved.monitor_id, moved.alert_type, 'completed', moved.retry_count, moved.max_retries, moved.error_detail, moved.created_at, now(), moved.service_message, moved.service_status
FROM moved;

-- name: RetryAlert :exec
-- Increment retry count and reset to pending for another attempt.
-- Clears processed_at so the stale-processing check won't pick it up
-- until it's dequeued again.
UPDATE alert_queue
SET status = 'pending',
    retry_count = retry_count + 1,
    error_detail = @error_detail,
    processed_at = NULL
WHERE id = $1;

-- name: FailAlertFinal :execrows
-- Move a permanently failed alert from alert_queue to alert_history.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE alert_queue.id = $1
    RETURNING alert_queue.id, alert_queue.monitor_id, alert_queue.alert_type, alert_queue.retry_count, alert_queue.max_retries, alert_queue.error_detail, alert_queue.created_at, alert_queue.service_message, alert_queue.service_status
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status)
SELECT moved.id, moved.monitor_id, moved.alert_type, 'failed', moved.retry_count + 1, moved.max_retries, @error_detail, moved.created_at, now(), moved.service_message, moved.service_status
FROM moved;

-- name: UpdateAlertChannelsCompleted :exec
-- Record which notification channels have been successfully sent.
-- Called on partial dispatch failure so retries skip already-sent channels.
UPDATE alert_queue
SET channels_completed = @channels_completed
WHERE id = $1;

-- name: ResetStaleProcessingToRetry :execrows
-- Reset stale processing alerts that still have retries left back to pending.
-- Called every poll tick by alertworker. Cheap when nothing is stale thanks to
-- SKIP LOCKED and partial index on status.
-- Uses processed_at (set by DequeueAlerts) instead of created_at to detect
-- genuinely stale processing — created_at reflects enqueue time, not when
-- the row entered processing state.
UPDATE alert_queue
SET status = 'pending',
    processed_at = NULL
WHERE id IN (
    SELECT id FROM alert_queue
    WHERE status = 'processing' AND monitoring_is_ready()
      AND processed_at < now() - interval '5 minutes'
      AND retry_count < max_retries
    FOR UPDATE SKIP LOCKED
);

-- name: ArchiveStaleProcessingFailed :execrows
-- Move stale processing alerts that have exhausted retries to alert_history.
-- Called every poll tick by alertworker alongside ResetStaleProcessingToRetry.
-- Uses processed_at (set by DequeueAlerts) instead of created_at to detect
-- genuinely stale processing.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE id IN (
        SELECT id FROM alert_queue
        WHERE status = 'processing' AND monitoring_is_ready()
          AND processed_at < now() - interval '5 minutes'
          AND retry_count >= max_retries
        FOR UPDATE SKIP LOCKED
    )
    RETURNING id, monitor_id, alert_type, retry_count, max_retries, error_detail, created_at, service_message, service_status
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status)
SELECT moved.id, moved.monitor_id, moved.alert_type, 'failed', moved.retry_count, moved.max_retries, moved.error_detail, moved.created_at, now(), moved.service_message, moved.service_status
FROM moved;
