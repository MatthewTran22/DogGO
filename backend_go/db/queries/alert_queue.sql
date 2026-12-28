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
      AND id <> ALL(COALESCE(sqlc.arg(excluded_ids)::uuid[], '{}'::uuid[]))
    ORDER BY created_at ASC
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: CompleteAlert :execrows
-- processing -> completed: move the alert to alert_history. At least one
-- channel was sent (or none applied). error_detail lists any channel that was
-- not sent; channel_results is the final per-channel outcome map.
-- CompleteAlert, FailAlertFinal and RetryAlert are the delivery state
-- machine's transitions (cmd/alertworker/delivery.go): each applies the
-- transition the worker's decide function chose and decides nothing itself.
-- The archival queries enumerate columns rather than SELECT *, so a new
-- alert_queue column must be added to both moves (and to 000020's stray-row
-- move) or it is silently dropped on the way to alert_history.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE alert_queue.id = @id AND alert_queue.status = 'processing'
    RETURNING alert_queue.id, alert_queue.monitor_id, alert_queue.alert_type, alert_queue.retry_count, alert_queue.max_retries, alert_queue.created_at, alert_queue.service_message, alert_queue.service_status
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status, channel_results)
SELECT moved.id, moved.monitor_id, moved.alert_type, 'completed', moved.retry_count, moved.max_retries, sqlc.narg('error_detail'), moved.created_at, now(), moved.service_message, moved.service_status, sqlc.arg('channel_results')::channel_results
FROM moved;

-- name: FailAlertFinal :execrows
-- processing -> failed: move the alert to alert_history. No channel was ever
-- sent. retry_count + 1 counts the final attempt.
WITH moved AS (
    DELETE FROM alert_queue
    WHERE alert_queue.id = @id AND alert_queue.status = 'processing'
    RETURNING alert_queue.id, alert_queue.monitor_id, alert_queue.alert_type, alert_queue.retry_count, alert_queue.max_retries, alert_queue.created_at, alert_queue.service_message, alert_queue.service_status
)
INSERT INTO alert_history (id, monitor_id, alert_type, status, retry_count, max_retries, error_detail, created_at, processed_at, service_message, service_status, channel_results)
SELECT moved.id, moved.monitor_id, moved.alert_type, 'failed', moved.retry_count + 1, moved.max_retries, sqlc.narg('error_detail'), moved.created_at, now(), moved.service_message, moved.service_status, sqlc.arg('channel_results')::channel_results
FROM moved;

-- name: RetryAlert :execrows
-- processing -> pending: another attempt on the next poll tick, retry_count
-- + 1. Clears processed_at so the stale-processing claim won't pick it up
-- until it's dequeued again. channels_completed mirrors the sent channels in
-- channel_results for older workers after a deploy rollback.
UPDATE alert_queue
SET status = 'pending',
    retry_count = retry_count + 1,
    error_detail = sqlc.narg('error_detail'),
    channel_results = sqlc.arg('channel_results')::channel_results,
    channels_completed = @channels_completed,
    processed_at = NULL
WHERE id = @id AND status = 'processing';

-- name: ClaimStaleProcessing :many
-- Claim alerts stuck in processing for over 5 minutes (a worker died
-- mid-attempt). The worker treats each as a transient attempt and applies the
-- transition decide chooses. Refreshing processed_at keeps the claim exclusive
-- for another 5 minutes without changing state. Uses processed_at (set by
-- DequeueAlerts) rather than created_at, which reflects enqueue time.
UPDATE alert_queue
SET processed_at = now()
WHERE id IN (
    SELECT id FROM alert_queue
    WHERE status = 'processing' AND monitoring_is_ready()
      AND processed_at < now() - interval '5 minutes'
    ORDER BY created_at ASC
    LIMIT @batch_size
    FOR UPDATE SKIP LOCKED
)
RETURNING *;
