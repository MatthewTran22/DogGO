-- Separate migration because 000001 was already applied on prod via a manual init.sql.
-- golang-migrate skips 000001 (IF NOT EXISTS makes it idempotent), then applies this.
ALTER TABLE monitors
    ADD CONSTRAINT chk_monitors_status
    CHECK (status IN ('pending', 'active', 'down', 'paused'));
