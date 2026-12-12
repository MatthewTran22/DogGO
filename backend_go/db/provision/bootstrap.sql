-- Run by provision.Bootstrap as the bootstrap superuser, after the role
-- exists. Makes doggo_app (provision.Role) own schema public and
-- every object in it that anyone else created. Objects that belong to an extension, indexes,
-- and sequences owned by a column follow their parent and are skipped.
-- REASSIGN OWNED is not used: the bootstrap superuser also owns system
-- objects.
DO $$
DECLARE
    owner regrole := 'doggo_app'::regrole;
    r record;
BEGIN
    IF (SELECT nspowner FROM pg_namespace WHERE nspname = 'public') <> owner THEN
        EXECUTE format('ALTER SCHEMA public OWNER TO %s', owner);
    END IF;

    FOR r IN
        SELECT c.oid::regclass AS obj, c.relkind
        FROM pg_class c
        WHERE c.relnamespace = 'public'::regnamespace
          AND c.relowner <> owner
          AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S', 'c')
          AND NOT EXISTS (SELECT 1 FROM pg_depend d
                          WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
          AND NOT (c.relkind = 'S' AND EXISTS (
                   SELECT 1 FROM pg_depend d
                   WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
                     AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a', 'i')))
    LOOP
        EXECUTE format('ALTER %s %s OWNER TO %s',
            CASE r.relkind
                WHEN 'S' THEN 'SEQUENCE'
                WHEN 'v' THEN 'VIEW'
                WHEN 'm' THEN 'MATERIALIZED VIEW'
                WHEN 'f' THEN 'FOREIGN TABLE'
                WHEN 'c' THEN 'TYPE'
                ELSE 'TABLE'
            END, r.obj, owner);
    END LOOP;

    FOR r IN
        SELECT p.oid::regprocedure AS obj, p.prokind
        FROM pg_proc p
        WHERE p.pronamespace = 'public'::regnamespace
          AND p.proowner <> owner
          AND NOT EXISTS (SELECT 1 FROM pg_depend d
                          WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
    LOOP
        EXECUTE format('ALTER %s %s OWNER TO %s',
            CASE r.prokind WHEN 'a' THEN 'AGGREGATE' ELSE 'ROUTINE' END, r.obj, owner);
    END LOOP;

    -- Domains, enums and ranges. Array and table row types follow their
    -- element type or table.
    FOR r IN
        SELECT t.oid::regtype AS obj, t.typtype
        FROM pg_type t
        WHERE t.typnamespace = 'public'::regnamespace
          AND t.typowner <> owner
          AND t.typtype IN ('d', 'e', 'r')
          AND NOT EXISTS (SELECT 1 FROM pg_depend d
                          WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype = 'e')
    LOOP
        EXECUTE format('ALTER %s %s OWNER TO %s',
            CASE r.typtype WHEN 'd' THEN 'DOMAIN' ELSE 'TYPE' END, r.obj, owner);
    END LOOP;

    -- Only the owner creates objects (already the default since PostgreSQL 15).
    REVOKE CREATE ON SCHEMA public FROM PUBLIC;
END
$$
