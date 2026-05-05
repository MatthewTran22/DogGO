-- Historical alert table for completed and permanently failed alerts.
-- Rows are moved here from alert_queue when they reach terminal states.
-- monitor_id intentionally has no FK to monitors — history survives monitor deletion.
CREATE TABLE alert_history (
    id           UUID PRIMARY KEY,
    monitor_id   UUID NOT NULL,
    alert_type   TEXT NOT NULL CHECK (alert_type IN ('down', 'recovery')),
    status       TEXT NOT NULL CHECK (status IN ('completed', 'failed')),
    retry_count  INTEGER NOT NULL DEFAULT 0,
    max_retries  INTEGER NOT NULL DEFAULT 3,
    error_detail TEXT,
    created_at   TIMESTAMPTZ NOT NULL,
    processed_at TIMESTAMPTZ,
    moved_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Index for looking up alert history by monitor.
CREATE INDEX idx_alert_history_monitor_created
    ON alert_history (monitor_id, created_at DESC);

-- Index for filtering alert history by type.
CREATE INDEX idx_alert_history_type_created
    ON alert_history (alert_type, created_at DESC);
