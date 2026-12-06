-- Fewer indexes on monitors so heartbeat updates can be HOT (#153, #159).
-- Prod began as a hand-run init.sql, so duplicates are dropped only if the
-- covering index exists.

DO $$
BEGIN
    -- Duplicates the UNIQUE (api_key) index.
    IF EXISTS (
        SELECT 1 FROM pg_index i
        JOIN pg_class c ON c.oid = i.indexrelid
        WHERE i.indrelid = 'monitors'::regclass
          AND i.indisunique
          AND i.indnkeyatts = 1
          AND i.indkey[0] = (SELECT attnum FROM pg_attribute
                             WHERE attrelid = 'monitors'::regclass AND attname = 'api_key')
          AND c.relname <> 'idx_monitors_api_key'
    ) THEN
        DROP INDEX IF EXISTS idx_monitors_api_key;
    ELSE
        RAISE NOTICE 'keeping idx_monitors_api_key: no unique index on monitors(api_key)';
    END IF;

    -- Duplicates PRIMARY KEY (user_id, provider).
    IF EXISTS (
        SELECT 1 FROM pg_index i
        JOIN pg_class c ON c.oid = i.indexrelid
        WHERE i.indrelid = 'user_providers'::regclass
          AND i.indkey[0] = (SELECT attnum FROM pg_attribute
                             WHERE attrelid = 'user_providers'::regclass AND attname = 'user_id')
          AND c.relname <> 'idx_user_providers_user_id'
    ) THEN
        DROP INDEX IF EXISTS idx_user_providers_user_id;
    ELSE
        RAISE NOTICE 'keeping idx_user_providers_user_id: no other index leads with user_id';
    END IF;
END $$;

-- Unused (stale check and reconcile both scan); it blocked HOT updates.
DROP INDEX IF EXISTS idx_monitors_trigger_at;

-- Room for HOT updates.
ALTER TABLE monitors SET (fillfactor = 90);
