ALTER TABLE users ALTER COLUMN monitor_limit SET DEFAULT 100;

UPDATE users
SET monitor_limit = 100
WHERE monitor_limit = 5;
