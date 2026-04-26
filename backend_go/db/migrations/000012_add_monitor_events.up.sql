-- Per-monitor event log: one row per state transition (first ping, down, recovery).
-- Drives the per-monitor analytics page and future uptime visualizations.
-- Cascades on monitor delete — events belong to their monitor.
CREATE TABLE monitor_events (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    monitor_id  UUID NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    event_type  TEXT NOT NULL CHECK (event_type IN ('first_ping', 'down', 'recovery')),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_monitor_events_monitor_occurred
    ON monitor_events (monitor_id, occurred_at DESC);

-- Backfill: seed historical first_ping rows for monitors that have ever pinged,
-- and a synthetic down row for monitors currently in the down state. Gives the
-- analytics page a non-empty starting point for existing monitors.
INSERT INTO monitor_events (monitor_id, event_type, occurred_at)
SELECT id, 'first_ping', last_ping_at
FROM monitors
WHERE last_ping_at IS NOT NULL;

INSERT INTO monitor_events (monitor_id, event_type, occurred_at)
SELECT id, 'down', COALESCE(trigger_at, now())
FROM monitors
WHERE status = 'down';
