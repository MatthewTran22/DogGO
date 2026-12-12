package dbtests

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/dbtest"
	"watchemgo/db/sqlc"
)

// TestMigration000020 runs the migrations up to 000019 in a throwaway schema,
// seeds alerts the way pre-000020 workers left them, then applies 000020 and
// its down migration. The schema keeps it apart from the shared test tables.
func TestMigration000020(t *testing.T) {
	// Creating a schema needs the superuser: doggo_app owns only public.
	_, pool := dbtest.Open(t)
	ctx := context.Background()

	const schema = "migration_000020_test"
	_, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema: %v", err)
		}
	})

	u, err := url.Parse(dbtest.SuperuserURL(t))
	require.NoError(t, err)
	qs := u.Query()
	qs.Set("search_path", schema)
	u.RawQuery = qs.Encode()
	schemaURL := u.String()
	u.Scheme = "pgx5"

	source, err := iofs.New(os.DirFS("../../db/migrations"), ".")
	require.NoError(t, err)
	m, err := migrate.NewWithSourceInstance("iofs", source, u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = m.Close() })
	require.NoError(t, m.Migrate(19))

	conn, err := pgx.Connect(ctx, schemaURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	var userID, monitorID string
	require.NoError(t, conn.QueryRow(ctx, "INSERT INTO users (email) VALUES ('mig20@example.com') RETURNING id").Scan(&userID))
	require.NoError(t, conn.QueryRow(ctx,
		"INSERT INTO monitors (user_id, name, interval_sec) VALUES ($1, 'mig20', 60) RETURNING id", userID,
	).Scan(&monitorID))

	insert := func(status, channelsCompleted string) string {
		var id string
		require.NoError(t, conn.QueryRow(ctx,
			"INSERT INTO alert_queue (monitor_id, alert_type, status, channels_completed) VALUES ($1, 'down', $2, $3) RETURNING id",
			monitorID, status, channelsCompleted,
		).Scan(&id))
		return id
	}
	none := insert("pending", "")
	two := insert("pending", "email,discord")
	sloppy := insert("processing", ",slack,")
	stray := insert("completed", "email") // pre-000020 CHECK still allowed it

	require.NoError(t, m.Migrate(20))

	results := func(table, id string) sqlc.ChannelResults {
		var r sqlc.ChannelResults
		require.NoError(t, conn.QueryRow(ctx, "SELECT channel_results FROM "+table+" WHERE id = $1", id).Scan(&r))
		return r
	}
	assert.Equal(t, sqlc.ChannelResults{}, results("alert_queue", none))
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "sent"}, results("alert_queue", two))
	assert.Equal(t, sqlc.ChannelResults{"slack": "sent"}, results("alert_queue", sloppy))

	// The stray terminal row moved to history, carrying its results.
	var n int
	require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE id = $1", stray).Scan(&n))
	assert.Equal(t, 0, n)
	var status string
	require.NoError(t, conn.QueryRow(ctx, "SELECT status FROM alert_history WHERE id = $1", stray).Scan(&status))
	assert.Equal(t, "completed", status)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent"}, results("alert_history", stray))

	// channels_completed is kept for rollback.
	var cc string
	require.NoError(t, conn.QueryRow(ctx, "SELECT channels_completed FROM alert_queue WHERE id = $1", two).Scan(&cc))
	assert.Equal(t, "email,discord", cc)

	// The narrowed CHECK rejects terminal states in the queue.
	_, err = conn.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, status) VALUES ($1, 'down', 'failed')", monitorID)
	assert.Error(t, err)

	// Down restores the wide CHECK and drops the column and domain.
	require.NoError(t, m.Migrate(19))
	_, err = conn.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, status) VALUES ($1, 'down', 'failed')", monitorID)
	assert.NoError(t, err)
	err = conn.QueryRow(ctx, "SELECT channel_results FROM alert_queue LIMIT 1").Scan(new(any))
	assert.Error(t, err, "channel_results is dropped by the down migration")

	// And up again from there (with a stray 'failed' row) still succeeds.
	if err := m.Migrate(20); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("re-apply 000020: %v", err)
	}
	require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM alert_history WHERE status = 'failed'").Scan(&n))
	assert.Equal(t, 1, n)
}
