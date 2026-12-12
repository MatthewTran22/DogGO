package db

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testDatabaseURL returns DATABASE_URL, skipping when it is unset.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("DATABASE_URL")
	if u == "" {
		t.Skip("skipping: DATABASE_URL not set")
	}
	return u
}

// migratedPool connects to the configured test database, applies all
// migrations, and closes the pool on cleanup.
func migratedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := testDatabaseURL(t)
	pool, err := Connect(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	t.Cleanup(pool.Close)
	require.NoError(t, RunMigrations(dbURL))
	return pool
}

// fakeSchemaPool creates a throwaway schema holding its own schema_migrations
// table and returns a pool whose search_path points at it. The real
// public.schema_migrations is never modified; the schema is dropped on cleanup.
// When withTable is false the schema has no schema_migrations table at all.
func fakeSchemaPool(t *testing.T, withTable bool) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()
	admin := migratedPool(t)
	ctx := context.Background()

	schema := fmt.Sprintf("wfr_test_%d", time.Now().UnixNano())
	_, err := admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	if withTable {
		_, err = admin.Exec(ctx, "CREATE TABLE "+schema+".schema_migrations (version bigint NOT NULL, dirty boolean NOT NULL)")
		require.NoError(t, err)
	}

	u, err := url.Parse(testDatabaseURL(t))
	require.NoError(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	pool, err := Connect(ctx, u.String())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	// Sanity check: the scoped pool must not see public.schema_migrations.
	var got string
	require.NoError(t, pool.QueryRow(ctx, "SHOW search_path").Scan(&got))
	require.Equal(t, schema, got)
	return admin, pool
}

func setFakeVersion(t *testing.T, pool *pgxpool.Pool, version uint, dirty bool) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx, "DELETE FROM schema_migrations")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO schema_migrations (version, dirty) VALUES ($1, $2)", int64(version), dirty)
	require.NoError(t, err)
}

// syncBuffer is a goroutine-safe log sink that signals when a substring appears.
type syncBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	want    string
	matched chan struct{}
	once    sync.Once
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	if b.want != "" && strings.Contains(b.buf.String(), b.want) {
		b.once.Do(func() { close(b.matched) })
	}
	return n, err
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLog(t *testing.T, want string) *syncBuffer {
	t.Helper()
	b := &syncBuffer{want: want, matched: make(chan struct{})}
	prev := log.Writer()
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(prev) })
	return b
}

// withoutMigrations empties the embedded migrations FS for the test.
func withoutMigrations(t *testing.T) {
	t.Helper()
	orig := migrations
	migrations = embed.FS{}
	t.Cleanup(func() { migrations = orig })
}

// diskLatestVersion independently computes the highest *.up.sql version from
// the on-disk migrations directory.
func diskLatestVersion(t *testing.T) uint {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	require.NoError(t, err)
	var latest uint
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		prefix, _, ok := strings.Cut(name, "_")
		require.True(t, ok, name)
		v, err := strconv.ParseUint(prefix, 10, 32)
		require.NoError(t, err, name)
		if uint(v) > latest {
			latest = uint(v)
		}
	}
	require.NotZero(t, latest)
	return latest
}

// ---------------------------------------------------------------------------
// latestMigrationVersion
// ---------------------------------------------------------------------------

func TestLatestMigrationVersion_MatchesDisk(t *testing.T) {
	got, err := latestMigrationVersion()
	require.NoError(t, err)
	assert.Equal(t, diskLatestVersion(t), got)
}

func TestLatestMigrationVersion_MissingDirectory(t *testing.T) {
	withoutMigrations(t)

	_, err := latestMigrationVersion()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read migrations dir")
}

func TestMigrationFileRE(t *testing.T) {
	cases := map[string]string{
		"000009_alert_queue_and_trigger.up.sql": "000009",
		"000016_checkpoint_renewal_lock.up.sql": "000016",
	}
	for name, want := range cases {
		m := migrationFileRE.FindStringSubmatch(name)
		require.NotNil(t, m, name)
		assert.Equal(t, want, m[1])
	}
	for _, name := range []string{
		"000009_alert_queue_and_trigger.down.sql",
		"README.md",
		"abc_x.up.sql",
		"000001.up.sql",
	} {
		assert.Nil(t, migrationFileRE.FindStringSubmatch(name), name)
	}
}

// ---------------------------------------------------------------------------
// Connect
// ---------------------------------------------------------------------------

func TestConnect_BadURL(t *testing.T) {
	pool, err := Connect(context.Background(), "postgres://user:pass@localhost:5432/db?sslmode=bogus")
	require.Error(t, err)
	assert.Nil(t, pool)
	assert.Contains(t, err.Error(), "parse database URL")
}

func TestConnect_PingFailure(t *testing.T) {
	// Port 1 on loopback refuses connections immediately.
	pool, err := Connect(context.Background(), "postgres://user:pass@127.0.0.1:1/db?sslmode=disable&connect_timeout=2")
	require.Error(t, err)
	assert.Nil(t, pool)
	assert.Contains(t, err.Error(), "ping database")
}

func TestConnect_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pool, err := Connect(ctx, "postgres://user:pass@127.0.0.1:1/db?sslmode=disable")
	require.Error(t, err)
	assert.Nil(t, pool)
}

func TestConnect_DefaultsAndDBMaxConns(t *testing.T) {
	dbURL := testDatabaseURL(t)
	cases := []struct {
		env  string
		want int32
	}{
		{"", 25},
		{"7", 7},
		{"0", 25},           // non-positive ignored
		{"-3", 25},          // negative ignored
		{"abc", 25},         // unparsable ignored
		{"99999999999", 25}, // overflows int32 -> ignored
	}
	for _, tc := range cases {
		t.Run("DB_MAX_CONNS="+tc.env, func(t *testing.T) {
			t.Setenv("DB_MAX_CONNS", tc.env)
			pool, err := Connect(context.Background(), dbURL)
			if err != nil {
				t.Fatalf("configured test database unavailable: %v", err)
			}
			defer pool.Close()
			cfg := pool.Config()
			assert.Equal(t, tc.want, cfg.MaxConns)
			assert.Equal(t, int32(2), cfg.MinConns)
			assert.Equal(t, 30*time.Minute, cfg.MaxConnLifetime)
			assert.Equal(t, 5*time.Minute, cfg.MaxConnIdleTime)
			assert.Equal(t, 30*time.Second, cfg.HealthCheckPeriod)
			require.NoError(t, pool.Ping(context.Background()))
		})
	}
}

func TestPoolConfig_DurabilitySettings(t *testing.T) {
	cfg, err := poolConfig("postgres://u:p@db.example.invalid:5432/app?sslmode=disable")
	require.NoError(t, err)
	assert.Equal(t, 3*time.Second, cfg.ConnConfig.ConnectTimeout)
	assert.Equal(t, 2*time.Second, cfg.PingTimeout)
	assert.NotNil(t, cfg.ConnConfig.DialFunc)
}

func TestPoolConfig_URLConnectTimeoutWins(t *testing.T) {
	cfg, err := poolConfig("postgres://u:p@db.example.invalid:5432/app?sslmode=disable&connect_timeout=7")
	require.NoError(t, err)
	assert.Equal(t, 7*time.Second, cfg.ConnConfig.ConnectTimeout)
}

func TestPoolConfig_ConnectTimeoutBoundsAnUnreachableHost(t *testing.T) {
	// 192.0.2.0/24 (TEST-NET-1) is reserved and never routed: the connect
	// attempt hangs until our timeout instead of the OS's minutes.
	cfg, err := poolConfig("postgres://u:p@192.0.2.1:5432/app?sslmode=disable&connect_timeout=1")
	require.NoError(t, err)
	start := time.Now()
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	defer pool.Close()
	err = pool.Ping(context.Background())
	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second)
}

// ---------------------------------------------------------------------------
// WaitForReady
// ---------------------------------------------------------------------------

func TestWaitForReady_ReadyImmediately(t *testing.T) {
	pool := migratedPool(t)
	start := time.Now()
	require.NoError(t, WaitForReady(context.Background(), pool, 5*time.Second))
	// Ready on the first query; must not wait for a 2s poll tick.
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestWaitForReady_NewerVersionIsReady(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want+1, false)
	require.NoError(t, WaitForReady(context.Background(), pool, 5*time.Second))
}

func TestWaitForReady_OlderVersionTimesOut(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want-1, false)
	logs := captureLog(t, "")

	err = WaitForReady(context.Background(), pool, 50*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), fmt.Sprintf("timed out waiting for schema migration version %d", want))
	assert.Contains(t, logs.String(), fmt.Sprintf("schema at version %d, waiting for version %d", want-1, want))
}

func TestWaitForReady_DirtyLatestTimesOut(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want, true)
	logs := captureLog(t, "")

	err = WaitForReady(context.Background(), pool, 50*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, logs.String(), fmt.Sprintf("migration %d is dirty", want))
}

func TestWaitForReady_MissingTableTimesOut(t *testing.T) {
	_, pool := fakeSchemaPool(t, false)
	logs := captureLog(t, "")

	err := WaitForReady(context.Background(), pool, 50*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, logs.String(), "schema not ready")
}

func TestWaitForReady_EmptyTableTimesOut(t *testing.T) {
	_, pool := fakeSchemaPool(t, true) // table exists, no rows -> pgx.ErrNoRows
	logs := captureLog(t, "")

	err := WaitForReady(context.Background(), pool, 50*time.Millisecond)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, logs.String(), "schema not ready")
	assert.Contains(t, logs.String(), "no rows")
}

func TestWaitForReady_ParentContextCancelled(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want-1, false)
	logs := captureLog(t, "waiting for version")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- WaitForReady(ctx, pool, time.Minute) }()

	<-logs.matched // first poll observed the old version
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
		assert.False(t, errors.Is(err, context.DeadlineExceeded))
	case <-time.After(10 * time.Second):
		t.Fatal("WaitForReady did not return after parent context cancel")
	}
}

func TestWaitForReady_WaitsThenBecomesReady(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want, true) // migration in progress
	logs := captureLog(t, "is dirty")

	done := make(chan error, 1)
	go func() { done <- WaitForReady(context.Background(), pool, 30*time.Second) }()

	<-logs.matched // first poll saw the dirty row
	_, err = pool.Exec(context.Background(), "UPDATE schema_migrations SET dirty = false")
	require.NoError(t, err)

	// WaitForReady polls every 2s (hardcoded), so allow a few ticks.
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("WaitForReady did not notice the completed migration")
	}
}

func TestWaitForReady_NoEmbeddedMigrations(t *testing.T) {
	withoutMigrations(t)

	// The version lookup fails before the pool is ever used.
	err := WaitForReady(context.Background(), nil, time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "determine latest migration version")
}

// ---------------------------------------------------------------------------
// RunMigrations and the shared readiness rule
// ---------------------------------------------------------------------------

// schemaReady is the rule RunMigrations and WaitForReady share.
func TestSchemaReady(t *testing.T) {
	for _, tc := range []struct {
		version, want uint
		dirty, ready  bool
	}{
		{20, 21, false, false},
		{21, 21, false, true},
		{22, 21, false, true},
		{21, 21, true, false},
		{22, 21, true, false},
	} {
		assert.Equalf(t, tc.ready, schemaReady(tc.version, tc.want, tc.dirty), "%+v", tc)
	}
}

// An image rolled back onto a newer schema must start: RunMigrations leaves
// a schema newer than its own migrations alone instead of failing.
func TestRunMigrations_NewerSchemaIsNoOp(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want+1, false)

	require.NoError(t, RunMigrations(pool.Config().ConnString()))

	var version uint
	require.NoError(t, pool.QueryRow(context.Background(), "SELECT version FROM schema_migrations").Scan(&version))
	assert.Equal(t, want+1, version, "the newer version must be kept")
	var tables int
	require.NoError(t, pool.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_tables WHERE schemaname = current_schema() AND tablename = 'users'").Scan(&tables))
	assert.Zero(t, tables, "no migration may run")
}

func TestRunMigrations_DirtySchemaFails(t *testing.T) {
	_, pool := fakeSchemaPool(t, true)
	want, err := latestMigrationVersion()
	require.NoError(t, err)
	setFakeVersion(t, pool, want+1, true)

	err = RunMigrations(pool.Config().ConnString())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is dirty")
}

func TestRunMigrations_InvalidURLHidesPassword(t *testing.T) {
	err := RunMigrations("postgres://u:secret@%zz")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
}
