DROP TABLE IF EXISTS alert_queue;
DROP INDEX IF EXISTS idx_monitors_trigger_at;
ALTER TABLE monitors DROP COLUMN IF EXISTS trigger_at;
