package provision_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db"
	"watchemgo/db/dbtest"
	"watchemgo/db/provision"
)

// freshDatabase creates an empty database on the test server and returns its
// superuser URL; it is dropped when the test ends. doggo_app is per server, so
// these tests reset its password like every other Postgres-backed test.
func freshDatabase(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	superuserURL := dbtest.SuperuserURL(t)
	admin, err := pgx.Connect(ctx, superuserURL)
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	name := fmt.Sprintf("doggo_provision_%d", time.Now().UnixNano())
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Logf("drop database %s: %v", name, err)
		}
	})
	u, err := url.Parse(superuserURL)
	require.NoError(t, err)
	u.Path = "/" + name
	return u.String()
}

func connect(t *testing.T, databaseURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

func appURL(t *testing.T, superuserURL string) string {
	t.Helper()
	u, err := provision.RoleURL(superuserURL, dbtest.Password)
	require.NoError(t, err)
	return u
}

// notOwnedByApp lists objects in schema public (and the schema itself) that
// doggo_app does not own, skipping what follows a parent (extension members,
// indexes, column-owned sequences, array and row types).
const notOwnedByApp = `
SELECT 'schema public' FROM pg_namespace WHERE nspname = 'public' AND nspowner::regrole::text <> 'doggo_app'
UNION ALL
SELECT c.oid::regclass::text FROM pg_class c
WHERE c.relnamespace = 'public'::regnamespace AND c.relowner::regrole::text <> 'doggo_app'
  AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S', 'c')
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
UNION ALL
SELECT p.oid::regprocedure::text FROM pg_proc p
WHERE p.pronamespace = 'public'::regnamespace AND p.proowner::regrole::text <> 'doggo_app'
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
UNION ALL
SELECT t.oid::regtype::text FROM pg_type t
WHERE t.typnamespace = 'public'::regnamespace AND t.typowner::regrole::text <> 'doggo_app' AND t.typtype IN ('d', 'e', 'r')
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype = 'e')`

func strayObjects(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), notOwnedByApp)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return got
}

// The upgrade path of an existing deployment: the schema was migrated by the
// superuser and holds one object of each kind it may own. Bootstrap hands
// all of them to doggo_app (extension members stay with the extension), runs
// again as a no-op, and doggo_app can then log in, use and migrate it.
func TestBootstrap_TakesOverASuperuserOwnedDatabase(t *testing.T) {
	ctx := context.Background()
	superuserURL := freshDatabase(t)
	require.NoError(t, db.RunMigrations(superuserURL), "the pre-role deployment migrated as the superuser")
	admin := connect(t, superuserURL)
	_, err := admin.Exec(ctx, `
		CREATE TABLE extra_table (id serial PRIMARY KEY, tags text[]);
		CREATE TABLE extra_partitioned (id int) PARTITION BY RANGE (id);
		CREATE VIEW extra_view AS SELECT id FROM extra_table;
		CREATE MATERIALIZED VIEW extra_matview AS SELECT id FROM extra_table;
		CREATE SEQUENCE extra_sequence;
		CREATE TYPE extra_composite AS (a int, b text);
		CREATE TYPE extra_enum AS ENUM ('a', 'b');
		CREATE TYPE extra_range AS RANGE (subtype = float8);
		CREATE DOMAIN extra_domain AS int CHECK (VALUE > 0);
		CREATE FUNCTION extra_function() RETURNS int LANGUAGE sql AS 'SELECT 1';
		CREATE PROCEDURE extra_procedure() LANGUAGE sql AS 'SELECT 1';
		CREATE AGGREGATE extra_aggregate(int) (sfunc = int4pl, stype = int);
		CREATE EXTENSION citext SCHEMA public;`)
	require.NoError(t, err)
	require.NotEmpty(t, strayObjects(t, admin))

	require.NoError(t, provision.Bootstrap(ctx, superuserURL, dbtest.Password))
	assert.Empty(t, strayObjects(t, admin))

	var extOwner string
	require.NoError(t, admin.QueryRow(ctx,
		"SELECT proowner::regrole::text FROM pg_proc WHERE proname = 'citext' AND pronamespace = 'public'::regnamespace LIMIT 1").Scan(&extOwner))
	assert.NotEqual(t, provision.Role, extOwner, "extension members stay with the extension")

	// Idempotent: a second run (every deploy) succeeds and changes nothing.
	require.NoError(t, provision.Bootstrap(ctx, superuserURL, dbtest.Password))
	assert.Empty(t, strayObjects(t, admin))

	// The SCRAM verifier Bootstrap computed is the one Postgres checks.
	var stored string
	require.NoError(t, admin.QueryRow(ctx, "SELECT rolpassword FROM pg_authid WHERE rolname = $1", provision.Role).Scan(&stored))
	assert.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$4096:"), "stored as a SCRAM verifier")
	app := connect(t, appURL(t, superuserURL))
	var user string
	require.NoError(t, app.QueryRow(ctx, "SELECT current_user").Scan(&user))
	assert.Equal(t, provision.Role, user)
	wrong, err := provision.RoleURL(superuserURL, "wrong-password")
	require.NoError(t, err)
	_, err = pgx.Connect(ctx, wrong)
	require.Error(t, err, "a wrong password must not log in")

	// As owner, doggo_app uses and alters what the superuser created.
	_, err = app.Exec(ctx, "INSERT INTO extra_table (tags) VALUES ('{a}'); REFRESH MATERIALIZED VIEW extra_matview; ALTER TABLE extra_table ADD COLUMN note text; DROP VIEW extra_view")
	require.NoError(t, err)
	require.NoError(t, db.RunMigrations(appURL(t, superuserURL)), "already migrated: a no-op as doggo_app")
	// Only the owner creates objects in public.
	var publicCreate bool
	require.NoError(t, admin.QueryRow(ctx, "SELECT has_schema_privilege('public', 'public', 'CREATE')").Scan(&publicCreate))
	assert.False(t, publicCreate)
}

// A new deployment: doggo_app runs every migration from an empty database.
func TestBootstrap_AppRoleMigratesFromScratch(t *testing.T) {
	ctx := context.Background()
	superuserURL := freshDatabase(t)
	require.NoError(t, provision.Bootstrap(ctx, superuserURL, dbtest.Password))
	require.NoError(t, db.RunMigrations(appURL(t, superuserURL)))

	admin := connect(t, superuserURL)
	want, err := migrationsCount(ctx, admin)
	require.NoError(t, err)
	assert.Positive(t, want)
	assert.Empty(t, strayObjects(t, admin), "everything the migrations created belongs to doggo_app")
}

func migrationsCount(ctx context.Context, conn *pgx.Conn) (int, error) {
	var version int
	var dirty bool
	err := conn.QueryRow(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty)
	if err == nil && dirty {
		err = fmt.Errorf("schema version %d is dirty", version)
	}
	return version, err
}

func TestBootstrap_RejectsNonSuperuser(t *testing.T) {
	ctx := context.Background()
	superuserURL := freshDatabase(t)
	require.NoError(t, provision.Bootstrap(ctx, superuserURL, dbtest.Password))

	err := provision.Bootstrap(ctx, appURL(t, superuserURL), dbtest.Password)
	require.ErrorContains(t, err, "must name the bootstrap superuser")
}

// doggo_app is an ordinary role: the superuser-only escapes are closed.
func TestAppRole_IsNotSuperuser(t *testing.T) {
	ctx := context.Background()
	superuserURL := freshDatabase(t)
	require.NoError(t, provision.Bootstrap(ctx, superuserURL, dbtest.Password))
	app := connect(t, appURL(t, superuserURL))

	var super, createDB, createRole, replication, bypassRLS, login bool
	require.NoError(t, app.QueryRow(ctx,
		"SELECT rolsuper, rolcreatedb, rolcreaterole, rolreplication, rolbypassrls, rolcanlogin FROM pg_roles WHERE rolname = current_user",
	).Scan(&super, &createDB, &createRole, &replication, &bypassRLS, &login))
	assert.False(t, super)
	assert.False(t, createDB)
	assert.False(t, createRole)
	assert.False(t, replication)
	assert.False(t, bypassRLS)
	assert.True(t, login)

	for _, stmt := range []string{
		"COPY (SELECT 1) TO PROGRAM 'true'",
		"SELECT pg_read_file('/etc/hostname')",
		"CREATE ROLE doggo_escalation",
		"ALTER SYSTEM SET work_mem = '1MB'",
		"CREATE DATABASE doggo_escalation",
	} {
		_, err := app.Exec(ctx, stmt)
		require.Error(t, err, stmt)
		assert.Contains(t, err.Error(), "permission denied", stmt)
	}
}
