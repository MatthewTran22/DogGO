-- Fewer indexes on monitors so heartbeat updates can be HOT (#153, #159).
-- idx_monitors_api_key duplicates UNIQUE (api_key); idx_user_providers_user_id
-- duplicates PRIMARY KEY (user_id, provider); idx_monitors_trigger_at is unused.
DROP INDEX IF EXISTS idx_monitors_api_key;
DROP INDEX IF EXISTS idx_user_providers_user_id;
DROP INDEX IF EXISTS idx_monitors_trigger_at;
ALTER TABLE monitors SET (fillfactor = 90);
