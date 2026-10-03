UPDATE users
SET monitor_limit = 5
WHERE monitor_limit = 100;

ALTER TABLE users ALTER COLUMN monitor_limit SET DEFAULT 5;
