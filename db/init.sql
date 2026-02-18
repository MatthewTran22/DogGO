CREATE TABLE IF NOT EXISTS users (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email      TEXT NOT NULL,
    name       TEXT,
    avatar_url TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS user_providers (
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider    TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    PRIMARY KEY (user_id, provider),
    UNIQUE (provider, provider_id)
);

CREATE TABLE IF NOT EXISTS monitors (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    api_key      UUID NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    interval_sec INTEGER NOT NULL DEFAULT 60,
    grace_period INTEGER NOT NULL DEFAULT 3,
    status       TEXT NOT NULL DEFAULT 'pending',
    last_ping_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_monitors_user_id ON monitors(user_id);
CREATE INDEX IF NOT EXISTS idx_monitors_api_key ON monitors(api_key);
