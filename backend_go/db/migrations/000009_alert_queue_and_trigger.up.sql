-- Add trigger_at to monitors: the absolute timestamp when the monitor should
-- be considered stale. Computed as last_ping_at + interval_sec * (grace_period + 1).
ALTER TABLE monitors ADD COLUMN trigger_at TIMESTAMPTZ;

-- Partial index for efficient polling by the stale checker process.
CREATE INDEX idx_monitors_trigger_at ON monitors (trigger_at)
    WHERE trigger_at IS NOT NULL AND status = 'active';

-- Backfill trigger_at for existing active monitors that have received a ping.
UPDATE monitors
SET trigger_at = last_ping_at + make_interval(secs => interval_sec * (grace_period + 1))
WHERE status = 'active' AND last_ping_at IS NOT NULL;

-- Alert queue table for asynchronous alert dispatch.
CREATE TABLE alert_queue (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    monitor_id   UUID NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    alert_type   TEXT NOT NULL CHECK (alert_type IN ('down', 'recovery')),
    status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'processing', 'completed', 'failed')),
    retry_count  INTEGER NOT NULL DEFAULT 0,
    max_retries  INTEGER NOT NULL DEFAULT 3,
    error_detail TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ
);

-- Partial index for the alert worker to efficiently poll pending alerts.
CREATE INDEX idx_alert_queue_pending ON alert_queue (created_at)
    WHERE status IN ('pending', 'processing');
