CREATE TABLE rate_limits (
    key_hash      BYTEA       NOT NULL,
    request_count INT         NOT NULL DEFAULT 1,
    window_start  TIMESTAMPTZ NOT NULL DEFAULT date_trunc('minute', now()),
    PRIMARY KEY (key_hash, window_start)
);

CREATE INDEX idx_rate_limits_window ON rate_limits (window_start);
