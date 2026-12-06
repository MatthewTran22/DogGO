DROP VIEW IF EXISTS monitors_live;
DROP FUNCTION IF EXISTS monitor_effective_status(text, timestamptz, timestamptz, timestamptz);
DROP FUNCTION IF EXISTS monitor_deadline(timestamptz, timestamptz);
DROP FUNCTION IF EXISTS monitor_grace_end(timestamptz, integer, integer);
DROP FUNCTION IF EXISTS monitor_due_at(timestamptz, integer);
DROP DOMAIN IF EXISTS liveness_time;
