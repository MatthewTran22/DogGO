-- Cheaper heartbeats: every heartbeat updates monitors.last_ping_at and
-- trigger_at, and each index on monitors costs a write per update. Measured on
-- 10k monitors, 0% of heartbeat updates were HOT (in-place) because trigger_at
-- was indexed, so every heartbeat rewrote all five index entries. (#153, #159)
--
-- Production was first built from a hand-run init.sql, so each redundant index
-- is dropped only if this database really has the index that covers it.

DO $$
BEGIN
    -- idx_monitors_api_key duplicates the UNIQUE (api_key) constraint's index.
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

    -- idx_user_providers_user_id (migration 000017) duplicates the leading
    -- column of PRIMARY KEY (user_id, provider).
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

-- Unused: the stale check filters on a CASE/GREATEST expression and the
-- recovery reconcile on an OR, so both scan the table (verified with EXPLAIN).
-- Indexing a column every heartbeat changes is what blocked HOT updates.
DROP INDEX IF EXISTS idx_monitors_trigger_at;

-- Leave room on each page for HOT updates. Applies to newly written pages;
-- existing pages fill in as rows are updated.
ALTER TABLE monitors SET (fillfactor = 90);
