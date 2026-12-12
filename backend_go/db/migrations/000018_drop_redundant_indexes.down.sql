ALTER TABLE monitors RESET (fillfactor);
CREATE INDEX IF NOT EXISTS idx_monitors_trigger_at ON monitors (trigger_at)
    WHERE trigger_at IS NOT NULL AND status = 'active';
CREATE INDEX IF NOT EXISTS idx_user_providers_user_id ON user_providers (user_id);
CREATE INDEX IF NOT EXISTS idx_monitors_api_key ON monitors (api_key);
