-- Provider listing, token lookups and the last-provider unlink guard all filter
-- user_providers by user_id; the only existing index is UNIQUE (provider,
-- provider_id), so those queries scanned the whole table. The table is small
-- (a few rows per user), so a plain CREATE INDEX holds the migration lock only
-- briefly (see .claude/rules/gotchas.md, Migrations).
CREATE INDEX IF NOT EXISTS idx_user_providers_user_id ON user_providers (user_id);
