-- Reverse the CHECK constraint added in 000002 up.
ALTER TABLE monitors
    DROP CONSTRAINT IF EXISTS chk_monitors_status;
