package sqlc_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db"
	"watchemgo/db/sqlc"
)

func init() {
	// go test sets cwd to the package dir (db/sqlc/), so .env is two levels up.
	_ = godotenv.Load("../../.env")
}

func databaseURL() string {
	if u := os.Getenv("DATABASE_URL"); u != "" {
		return u
	}
	return fmt.Sprintf("postgres://watchemgo:%s@localhost:5432/watchemgo?sslmode=disable", os.Getenv("POSTGRES_PASSWORD"))
}

// testSetup connects to Postgres, runs migrations, and returns *Queries plus
// the underlying pool (for raw SQL in edge-case tests). It registers a cleanup
// that truncates all tables after the test.
func testSetup(t *testing.T) (*sqlc.Queries, *pgxpool.Pool) {
	t.Helper()

	ctx := context.Background()
	dbURL := databaseURL()

	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping: cannot connect to Postgres: %v", err)
	}

	require.NoError(t, db.RunMigrations(dbURL))

	t.Cleanup(func() {
		// alert_history and rate_limits have no FK to other tables, so they must be truncated explicitly.
		_, err := pool.Exec(ctx, "TRUNCATE rate_limits, alert_history, monitors, user_providers, users CASCADE")
		if err != nil {
			t.Logf("cleanup truncate failed: %v", err)
		}
		pool.Close()
	})

	return sqlc.New(pool), pool
}

// createTestUser inserts a user and fails the test on error.
func createTestUser(t *testing.T, q *sqlc.Queries, email string) sqlc.User {
	t.Helper()
	user, err := q.CreateUser(context.Background(), sqlc.CreateUserParams{
		Email:     email,
		Name:      pgtype.Text{String: "Test User", Valid: true},
		AvatarUrl: pgtype.Text{String: "https://example.com/avatar.png", Valid: true},
	})
	require.NoError(t, err)
	return user
}

// createTestMonitor inserts a monitor and fails the test on error.
func createTestMonitor(t *testing.T, q *sqlc.Queries, userID uuid.UUID, name string) sqlc.Monitor {
	t.Helper()
	m, err := q.CreateMonitor(context.Background(), sqlc.CreateMonitorParams{
		UserID:      userID,
		Name:        name,
		IntervalSec: 60,
		GracePeriod: 3,
	})
	require.NoError(t, err)
	return m
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

func TestCreateUser(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		Email:     "alice@example.com",
		Name:      pgtype.Text{String: "Alice", Valid: true},
		AvatarUrl: pgtype.Text{String: "https://example.com/alice.png", Valid: true},
	})
	require.NoError(t, err)

	assert.NotEqual(t, uuid.Nil, user.ID)
	assert.Equal(t, "alice@example.com", user.Email)
	assert.Equal(t, "Alice", user.Name.String)
	assert.True(t, user.Name.Valid)
	assert.Equal(t, "https://example.com/alice.png", user.AvatarUrl.String)
	assert.True(t, user.AvatarUrl.Valid)
	assert.WithinDuration(t, time.Now(), user.CreatedAt, 5*time.Second)
}

func TestGetUserByID(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	created := createTestUser(t, q, "bob@example.com")

	fetched, err := q.GetUserByID(ctx, created.ID)
	require.NoError(t, err)

	assert.Equal(t, created.ID, fetched.ID)
	assert.Equal(t, created.Email, fetched.Email)
	assert.Equal(t, created.Name, fetched.Name)
	assert.Equal(t, created.AvatarUrl, fetched.AvatarUrl)
}

func TestGetUserByID_NotFound(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	_, err := q.GetUserByID(ctx, uuid.New())
	assert.Error(t, err)
}

// ---------------------------------------------------------------------------
// User Providers
// ---------------------------------------------------------------------------

func TestLinkProvider(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "provider@example.com")

	err := q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   "github",
		ProviderID: "gh-12345",
	})
	require.NoError(t, err)
}

func TestLinkProviderDuplicate(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "dup@example.com")
	params := sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   "github",
		ProviderID: "gh-99999",
	}

	require.NoError(t, q.LinkProvider(ctx, params))
	// Second insert with same (user_id, provider) should silently do nothing.
	require.NoError(t, q.LinkProvider(ctx, params))
}

func TestFindUserByProvider(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "find@example.com")
	require.NoError(t, q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   "google",
		ProviderID: "goog-111",
	}))

	found, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{
		Provider:   "google",
		ProviderID: "goog-111",
	})
	require.NoError(t, err)
	assert.Equal(t, user.ID, found.ID)
	assert.Equal(t, user.Email, found.Email)
}

func TestGetProvidersByUserID(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "multi@example.com")
	require.NoError(t, q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   "github",
		ProviderID: "gh-aaa",
	}))
	require.NoError(t, q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   "discord",
		ProviderID: "dc-bbb",
	}))

	providers, err := q.GetProvidersByUserID(ctx, user.ID)
	require.NoError(t, err)
	assert.Len(t, providers, 2)

	names := map[string]bool{}
	for _, p := range providers {
		names[p.Provider] = true
	}
	assert.True(t, names["github"])
	assert.True(t, names["discord"])
}

// ---------------------------------------------------------------------------
// Monitors
// ---------------------------------------------------------------------------

func TestCreateMonitor(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-create@example.com")
	m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID:      user.ID,
		Name:        "web-server",
		IntervalSec: 30,
		GracePeriod: 2,
	})
	require.NoError(t, err)

	assert.NotEqual(t, uuid.Nil, m.ID)
	assert.NotEqual(t, uuid.Nil, m.ApiKey)
	assert.Equal(t, user.ID, m.UserID)
	assert.Equal(t, "web-server", m.Name)
	assert.Equal(t, int32(30), m.IntervalSec)
	assert.Equal(t, int32(2), m.GracePeriod)
	assert.Equal(t, "pending", m.Status)
	assert.False(t, m.LastPingAt.Valid)
	assert.WithinDuration(t, time.Now(), m.CreatedAt, 5*time.Second)
}

func TestGetMonitorByID(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-getid@example.com")
	created := createTestMonitor(t, q, user.ID, "my-service")

	fetched, err := q.GetMonitorByID(ctx, created.ID)
	require.NoError(t, err)

	assert.Equal(t, created.ID, fetched.ID)
	assert.Equal(t, created.ApiKey, fetched.ApiKey)
	assert.Equal(t, created.Name, fetched.Name)
}

func TestListMonitorsByUserIDByCreated(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-created@example.com")
	first := createTestMonitor(t, q, user.ID, "svc-1")
	// Small sleep to ensure created_at ordering is deterministic.
	time.Sleep(10 * time.Millisecond)
	second := createTestMonitor(t, q, user.ID, "svc-2")

	rows, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
		UserID: user.ID,
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	// ORDER BY created_at DESC — second should come first.
	assert.Equal(t, second.ID, rows[0].ID)
	assert.Equal(t, first.ID, rows[1].ID)

	// Window function should report the total count on every row.
	assert.Equal(t, int64(2), rows[0].TotalCount)
	assert.Equal(t, int64(2), rows[1].TotalCount)
}

func TestListMonitorsByUserIDByName(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-name@example.com")
	createTestMonitor(t, q, user.ID, "charlie")
	createTestMonitor(t, q, user.ID, "alpha")
	createTestMonitor(t, q, user.ID, "bravo")

	rows, err := q.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{
		UserID: user.ID,
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ORDER BY name ASC
	assert.Equal(t, "alpha", rows[0].Name)
	assert.Equal(t, "bravo", rows[1].Name)
	assert.Equal(t, "charlie", rows[2].Name)
	assert.Equal(t, int64(3), rows[0].TotalCount)
}

func TestListMonitorsByUserIDByStatus(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-status@example.com")
	pending := createTestMonitor(t, q, user.ID, "pending-svc")
	active := createTestMonitor(t, q, user.ID, "active-svc")
	down := createTestMonitor(t, q, user.ID, "down-svc")

	// Activate the "active" monitor via heartbeat.
	_, err := q.RecordHeartbeat(ctx, active.ApiKey)
	require.NoError(t, err)

	// Activate and then force "down" status on down-svc.
	_, err = q.RecordHeartbeat(ctx, down.ApiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", down.ID)
	require.NoError(t, err)

	rows, err := q.ListMonitorsByUserIDByStatus(ctx, sqlc.ListMonitorsByUserIDByStatusParams{
		UserID: user.ID,
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ORDER BY: down(0) → active(1) → pending(2)
	assert.Equal(t, down.ID, rows[0].ID)
	assert.Equal(t, active.ID, rows[1].ID)
	assert.Equal(t, pending.ID, rows[2].ID)
}

func TestListMonitorsByUserIDByCreated_Search(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-search@example.com")
	createTestMonitor(t, q, user.ID, "prod-api")
	createTestMonitor(t, q, user.ID, "staging-api")
	createTestMonitor(t, q, user.ID, "db-replica")

	tests := []struct {
		name      string
		search    string
		wantCount int
		wantNames []string // nil = don't check names
	}{
		{"empty returns all", "", 3, nil},
		{"exact prefix", "prod", 1, []string{"prod-api"}},
		{"substring match", "api", 2, []string{"prod-api", "staging-api"}},
		{"case insensitive", "API", 2, []string{"prod-api", "staging-api"}},
		{"no match", "nonexistent", 0, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
				UserID: user.ID,
				Limit:  10,
				Offset: 0,
				Search: tt.search,
			})
			require.NoError(t, err)
			assert.Len(t, rows, tt.wantCount)

			if tt.wantCount > 0 {
				assert.Equal(t, int64(tt.wantCount), rows[0].TotalCount, "total_count should reflect filtered count")
			}

			if tt.wantNames != nil {
				names := make(map[string]bool)
				for _, r := range rows {
					names[r.Name] = true
				}
				for _, want := range tt.wantNames {
					assert.True(t, names[want], "expected %q in results", want)
				}
			}
		})
	}
}

func TestListMonitorsByUserIDByName_SearchAndSort(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-name-search@example.com")
	createTestMonitor(t, q, user.ID, "alpha-api")
	createTestMonitor(t, q, user.ID, "bravo-api")
	createTestMonitor(t, q, user.ID, "charlie-db")

	// Search for "api" with name sort — should return alpha-api, bravo-api in A-Z order.
	rows, err := q.ListMonitorsByUserIDByName(ctx, sqlc.ListMonitorsByUserIDByNameParams{
		UserID: user.ID,
		Limit:  10,
		Offset: 0,
		Search: "api",
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	assert.Equal(t, "alpha-api", rows[0].Name)
	assert.Equal(t, "bravo-api", rows[1].Name)
	assert.Equal(t, int64(2), rows[0].TotalCount)
}

func TestListMonitorsByUserIDByCreated_Tiebreaker(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-tiebreaker@example.com")
	first := createTestMonitor(t, q, user.ID, "svc-a")
	time.Sleep(10 * time.Millisecond)
	second := createTestMonitor(t, q, user.ID, "svc-b")
	time.Sleep(10 * time.Millisecond)
	third := createTestMonitor(t, q, user.ID, "svc-c")

	rows, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
		UserID: user.ID,
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ORDER BY created_at DESC — newest first.
	assert.Equal(t, third.ID, rows[0].ID)
	assert.Equal(t, second.ID, rows[1].ID)
	assert.Equal(t, first.ID, rows[2].ID)
}

func TestListMonitorsByUserIDByCreated_SpecialCharSearch(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-special@example.com")
	createTestMonitor(t, q, user.ID, "normal-svc")
	pctMon := createTestMonitor(t, q, user.ID, "100%-uptime")
	underMon := createTestMonitor(t, q, user.ID, "prod_db")

	t.Run("percent literal", func(t *testing.T) {
		// Search for "%" — should only match "100%-uptime", not everything.
		rows, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
			UserID: user.ID,
			Limit:  10,
			Offset: 0,
			Search: `\%`,
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, pctMon.ID, rows[0].ID)
	})

	t.Run("underscore literal", func(t *testing.T) {
		// Search for "_" — should only match "prod_db", not single-char wildcards.
		rows, err := q.ListMonitorsByUserIDByCreated(ctx, sqlc.ListMonitorsByUserIDByCreatedParams{
			UserID: user.ID,
			Limit:  10,
			Offset: 0,
			Search: `\_`,
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, underMon.ID, rows[0].ID)
	})
}

func TestUpdateMonitor(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-update@example.com")
	created := createTestMonitor(t, q, user.ID, "old-name")

	updated, err := q.UpdateMonitor(ctx, sqlc.UpdateMonitorParams{
		ID:          created.ID,
		Name:        "new-name",
		IntervalSec: 120,
		GracePeriod: 5,
		UserID:      user.ID,
	})
	require.NoError(t, err)

	assert.Equal(t, created.ID, updated.ID)
	assert.Equal(t, "new-name", updated.Name)
	assert.Equal(t, int32(120), updated.IntervalSec)
	assert.Equal(t, int32(5), updated.GracePeriod)
	// api_key should not change on update.
	assert.Equal(t, created.ApiKey, updated.ApiKey)
}

func TestDeleteMonitor(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-delete@example.com")
	created := createTestMonitor(t, q, user.ID, "to-delete")

	result, err := q.DeleteMonitor(ctx, sqlc.DeleteMonitorParams{
		ID:     created.ID,
		UserID: user.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.RowsAffected())

	_, err = q.GetMonitorByID(ctx, created.ID)
	assert.Error(t, err)
}

func TestRotateAPIKey(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-rotate@example.com")
	created := createTestMonitor(t, q, user.ID, "rotate-svc")

	newKey, err := q.RotateAPIKey(ctx, sqlc.RotateAPIKeyParams{
		ID:     created.ID,
		UserID: user.ID,
	})
	require.NoError(t, err)

	assert.NotEqual(t, uuid.Nil, newKey)
	assert.NotEqual(t, created.ApiKey, newKey)

	// Verify the new key is set on the monitor.
	fetched, err := q.GetMonitorByID(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, newKey, fetched.ApiKey)
}

func TestRecordHeartbeat(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-heartbeat@example.com")

	t.Run("pending to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-pending")

		assert.Equal(t, "pending", m.Status)
		assert.False(t, m.LastPingAt.Valid)

		row, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status)
		assert.True(t, row.LastPingAt.Valid)
		assert.WithinDuration(t, time.Now(), row.LastPingAt.Time, 5*time.Second)
		assert.Equal(t, "pending", row.PreviousStatus, "previous_status should capture the pre-update status")
	})

	t.Run("down to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-down")

		// Activate via heartbeat, then force status to "down".
		_, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", m.ID)
		require.NoError(t, err)

		row, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status, "down monitor should transition to active")
		assert.Equal(t, "down", row.PreviousStatus, "previous_status should be 'down' for recovery detection")
	})

	t.Run("active to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-active")

		// First heartbeat: pending → active.
		_, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)

		// Second heartbeat: active → active.
		row, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status, "status should remain active")
		assert.Equal(t, "active", row.PreviousStatus, "previous_status should be 'active' (no recovery alert)")
	})
}

// ---------------------------------------------------------------------------
// Ownership Scoping (negative tests)
// ---------------------------------------------------------------------------

func TestDeleteMonitor_WrongUser(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "owner-del@example.com")
	other := createTestUser(t, q, "other-del@example.com")
	monitor := createTestMonitor(t, q, owner.ID, "owned-svc")

	result, err := q.DeleteMonitor(ctx, sqlc.DeleteMonitorParams{
		ID:     monitor.ID,
		UserID: other.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), result.RowsAffected())

	// Monitor should still exist.
	_, err = q.GetMonitorByID(ctx, monitor.ID)
	require.NoError(t, err)
}

func TestUpdateMonitor_WrongUser(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "owner-upd@example.com")
	other := createTestUser(t, q, "other-upd@example.com")
	monitor := createTestMonitor(t, q, owner.ID, "owned-svc")

	_, err := q.UpdateMonitor(ctx, sqlc.UpdateMonitorParams{
		ID:          monitor.ID,
		Name:        "hijacked",
		IntervalSec: 999,
		GracePeriod: 999,
		UserID:      other.ID,
	})
	assert.Error(t, err) // no rows returned

	// Monitor should be unchanged.
	fetched, err := q.GetMonitorByID(ctx, monitor.ID)
	require.NoError(t, err)
	assert.Equal(t, "owned-svc", fetched.Name)
}

func TestRotateAPIKey_WrongUser(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "owner-rot@example.com")
	other := createTestUser(t, q, "other-rot@example.com")
	monitor := createTestMonitor(t, q, owner.ID, "owned-svc")

	_, err := q.RotateAPIKey(ctx, sqlc.RotateAPIKeyParams{
		ID:     monitor.ID,
		UserID: other.ID,
	})
	assert.Error(t, err) // no rows returned

	// API key should be unchanged.
	fetched, err := q.GetMonitorByID(ctx, monitor.ID)
	require.NoError(t, err)
	assert.Equal(t, monitor.ApiKey, fetched.ApiKey)
}

// ---------------------------------------------------------------------------
// Alert Queue
// ---------------------------------------------------------------------------

func TestEnqueueAlert(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "enqueue@example.com")
	m := createTestMonitor(t, q, user.ID, "enqueue-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	assert.NotEqual(t, uuid.Nil, alert.ID)
	assert.Equal(t, m.ID, alert.MonitorID)
	assert.Equal(t, "down", alert.AlertType)
	assert.Equal(t, "pending", alert.Status)
	assert.Equal(t, int32(0), alert.RetryCount)
	assert.Equal(t, int32(3), alert.MaxRetries)
	assert.Equal(t, "", alert.ChannelsCompleted)
	assert.False(t, alert.ErrorDetail.Valid)
	assert.WithinDuration(t, time.Now(), alert.CreatedAt, 5*time.Second)
}

func TestDequeueAlerts(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "dequeue@example.com")
	m := createTestMonitor(t, q, user.ID, "dequeue-svc")

	// Enqueue 3 alerts.
	for i := 0; i < 3; i++ {
		_, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
			MonitorID: m.ID,
			AlertType: "down",
		})
		require.NoError(t, err)
	}

	t.Run("batch dequeue", func(t *testing.T) {
		dequeued, err := q.DequeueAlerts(ctx, 2)
		require.NoError(t, err)
		assert.Len(t, dequeued, 2)
		for _, a := range dequeued {
			assert.Equal(t, "processing", a.Status)
		}

		// Dequeue remaining.
		remaining, err := q.DequeueAlerts(ctx, 10)
		require.NoError(t, err)
		assert.Len(t, remaining, 1)
	})

	t.Run("SKIP LOCKED", func(t *testing.T) {
		// Enqueue a fresh alert for this sub-test.
		alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
			MonitorID: m.ID,
			AlertType: "down",
		})
		require.NoError(t, err)

		// Begin a transaction and lock the alert row with FOR UPDATE.
		tx, err := pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck

		_, err = tx.Exec(ctx, "SELECT id FROM alert_queue WHERE id = $1 FOR UPDATE", alert.ID)
		require.NoError(t, err)

		// Dequeue from a separate connection — the locked alert should be skipped.
		dequeued, err := q.DequeueAlerts(ctx, 10)
		require.NoError(t, err)
		for _, a := range dequeued {
			assert.NotEqual(t, alert.ID, a.ID, "locked alert should be skipped by SKIP LOCKED")
		}
	})
}

func TestCompleteAlert(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "complete@example.com")
	m := createTestMonitor(t, q, user.ID, "complete-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	dequeued, err := q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)
	require.Len(t, dequeued, 1)
	assert.Equal(t, alert.ID, dequeued[0].ID)

	// Complete the alert.
	rowsAffected, err := q.CompleteAlert(ctx, alert.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rowsAffected)

	// Verify it's gone from alert_queue.
	var queueCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE id = $1", alert.ID).Scan(&queueCount)
	require.NoError(t, err)
	assert.Equal(t, 0, queueCount, "alert should be removed from alert_queue")

	// Verify it's in alert_history with status='completed'.
	var hist sqlc.AlertHistory
	err = pool.QueryRow(ctx,
		"SELECT id, monitor_id, alert_type, status, retry_count FROM alert_history WHERE id = $1",
		alert.ID,
	).Scan(&hist.ID, &hist.MonitorID, &hist.AlertType, &hist.Status, &hist.RetryCount)
	require.NoError(t, err)
	assert.Equal(t, alert.ID, hist.ID)
	assert.Equal(t, m.ID, hist.MonitorID)
	assert.Equal(t, "down", hist.AlertType)
	assert.Equal(t, "completed", hist.Status)
	assert.Equal(t, int32(0), hist.RetryCount)
}

func TestRetryAlert(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "retry@example.com")
	m := createTestMonitor(t, q, user.ID, "retry-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	_, err = q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)

	// Retry the alert.
	err = q.RetryAlert(ctx, sqlc.RetryAlertParams{
		ID:          alert.ID,
		ErrorDetail: pgtype.Text{String: "connection refused", Valid: true},
	})
	require.NoError(t, err)

	// Verify retry_count incremented, status reset to pending, error_detail stored.
	var status string
	var retryCount int32
	var errorDetail pgtype.Text
	err = pool.QueryRow(ctx,
		"SELECT status, retry_count, error_detail FROM alert_queue WHERE id = $1",
		alert.ID,
	).Scan(&status, &retryCount, &errorDetail)
	require.NoError(t, err)
	assert.Equal(t, "pending", status)
	assert.Equal(t, int32(1), retryCount)
	assert.True(t, errorDetail.Valid)
	assert.Equal(t, "connection refused", errorDetail.String)
}

func TestFailAlertFinal(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "fail@example.com")
	m := createTestMonitor(t, q, user.ID, "fail-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	_, err = q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)

	// Permanently fail the alert.
	rowsAffected, err := q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{
		ID:          alert.ID,
		ErrorDetail: pgtype.Text{String: "all channels exhausted", Valid: true},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), rowsAffected)

	// Verify it's gone from alert_queue.
	var queueCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE id = $1", alert.ID).Scan(&queueCount)
	require.NoError(t, err)
	assert.Equal(t, 0, queueCount)

	// Verify it's in alert_history with status='failed'.
	var hist sqlc.AlertHistory
	err = pool.QueryRow(ctx,
		"SELECT id, monitor_id, alert_type, status, retry_count, error_detail FROM alert_history WHERE id = $1",
		alert.ID,
	).Scan(&hist.ID, &hist.MonitorID, &hist.AlertType, &hist.Status, &hist.RetryCount, &hist.ErrorDetail)
	require.NoError(t, err)
	assert.Equal(t, alert.ID, hist.ID)
	assert.Equal(t, "failed", hist.Status)
	// FailAlertFinal does retry_count + 1 in the INSERT.
	assert.Equal(t, int32(1), hist.RetryCount)
	assert.True(t, hist.ErrorDetail.Valid)
	assert.Equal(t, "all channels exhausted", hist.ErrorDetail.String)
}

func TestUpdateAlertChannelsCompleted(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "channels@example.com")
	m := createTestMonitor(t, q, user.ID, "channels-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	_, err = q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)

	// Update channels_completed.
	err = q.UpdateAlertChannelsCompleted(ctx, sqlc.UpdateAlertChannelsCompletedParams{
		ID:                alert.ID,
		ChannelsCompleted: "email,discord",
	})
	require.NoError(t, err)

	// Verify the value persists.
	var channelsCompleted string
	err = pool.QueryRow(ctx,
		"SELECT channels_completed FROM alert_queue WHERE id = $1",
		alert.ID,
	).Scan(&channelsCompleted)
	require.NoError(t, err)
	assert.Equal(t, "email,discord", channelsCompleted)
}

func TestResetStaleProcessingToRetry(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "stale-retry@example.com")
	m := createTestMonitor(t, q, user.ID, "stale-retry-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	_, err = q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)

	// Backdate processed_at to >5 minutes ago so the stale check triggers.
	// DequeueAlerts sets processed_at = now(), so we override it here.
	_, err = pool.Exec(ctx,
		"UPDATE alert_queue SET processed_at = now() - interval '10 minutes' WHERE id = $1",
		alert.ID,
	)
	require.NoError(t, err)

	// retry_count (0) < max_retries (3) — should be reset to pending.
	rowsAffected, err := q.ResetStaleProcessingToRetry(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rowsAffected)

	// Verify status is back to pending.
	var status string
	err = pool.QueryRow(ctx, "SELECT status FROM alert_queue WHERE id = $1", alert.ID).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, "pending", status)
}

func TestArchiveStaleProcessingFailed(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "stale-fail@example.com")
	m := createTestMonitor(t, q, user.ID, "stale-fail-svc")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: "down",
	})
	require.NoError(t, err)

	// Dequeue to move to processing.
	_, err = q.DequeueAlerts(ctx, 1)
	require.NoError(t, err)

	// Set retry_count >= max_retries and backdate processed_at.
	// DequeueAlerts sets processed_at = now(), so we override it here.
	_, err = pool.Exec(ctx,
		"UPDATE alert_queue SET retry_count = max_retries, processed_at = now() - interval '10 minutes' WHERE id = $1",
		alert.ID,
	)
	require.NoError(t, err)

	// Should be archived to alert_history.
	rowsAffected, err := q.ArchiveStaleProcessingFailed(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rowsAffected)

	// Verify it's gone from alert_queue.
	var queueCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM alert_queue WHERE id = $1", alert.ID).Scan(&queueCount)
	require.NoError(t, err)
	assert.Equal(t, 0, queueCount)

	// Verify it's in alert_history with status='failed'.
	var histStatus string
	err = pool.QueryRow(ctx, "SELECT status FROM alert_history WHERE id = $1", alert.ID).Scan(&histStatus)
	require.NoError(t, err)
	assert.Equal(t, "failed", histStatus)
}

func TestFindMarkStaleAndEnqueueAlerts(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "stale-mark@example.com")
	m := createTestMonitor(t, q, user.ID, "stale-mark-svc")

	// Activate the monitor via heartbeat so status='active' and trigger_at is set.
	_, err := q.RecordHeartbeat(ctx, m.ApiKey)
	require.NoError(t, err)

	// Set trigger_at to the past so the stale check picks it up.
	_, err = pool.Exec(ctx, "UPDATE monitors SET trigger_at = now() - interval '1 minute' WHERE id = $1", m.ID)
	require.NoError(t, err)

	// First call should mark the monitor down and enqueue an alert.
	marked, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Len(t, marked, 1)
	assert.Equal(t, m.ID, marked[0].ID)
	assert.Equal(t, m.Name, marked[0].Name)

	// Verify monitor status changed to 'down'.
	fetched, err := q.GetMonitorByID(ctx, m.ID)
	require.NoError(t, err)
	assert.Equal(t, "down", fetched.Status)

	// Verify alert enqueued in alert_queue.
	var alertCount int
	err = pool.QueryRow(ctx,
		"SELECT count(*) FROM alert_queue WHERE monitor_id = $1 AND alert_type = 'down'",
		m.ID,
	).Scan(&alertCount)
	require.NoError(t, err)
	assert.Equal(t, 1, alertCount)

	// Second call should return empty — already marked down.
	marked2, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	assert.Empty(t, marked2)
}

// ---------------------------------------------------------------------------
// Rate Limits
// ---------------------------------------------------------------------------

func TestCheckAndIncrementRateLimit_FirstRequest(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	keyHash := sha256Hash("test-api-key-1")

	count, err := q.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)
	assert.Equal(t, int32(1), count, "first request should return count=1")
}

func TestCheckAndIncrementRateLimit_Increments(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	keyHash := sha256Hash("test-api-key-2")

	for i := int32(1); i <= 5; i++ {
		count, err := q.CheckAndIncrementRateLimit(ctx, keyHash)
		require.NoError(t, err)
		assert.Equal(t, i, count, "request %d should return count=%d", i, i)
	}
}

func TestCheckAndIncrementRateLimit_IndependentKeys(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	keyA := sha256Hash("key-a")
	keyB := sha256Hash("key-b")

	// Increment keyA 3 times.
	for range 3 {
		_, err := q.CheckAndIncrementRateLimit(ctx, keyA)
		require.NoError(t, err)
	}

	// keyB should start at 1, independent of keyA.
	count, err := q.CheckAndIncrementRateLimit(ctx, keyB)
	require.NoError(t, err)
	assert.Equal(t, int32(1), count, "keyB should have its own counter")

	// keyA should continue from 3.
	count, err = q.CheckAndIncrementRateLimit(ctx, keyA)
	require.NoError(t, err)
	assert.Equal(t, int32(4), count, "keyA should continue incrementing")
}

func TestCleanupOldRateLimits(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	keyHash := sha256Hash("cleanup-key")

	// Insert a rate limit entry, then backdate it to >5 minutes ago.
	_, err := q.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)

	_, err = pool.Exec(ctx,
		"UPDATE rate_limits SET window_start = now() - interval '10 minutes' WHERE key_hash = $1",
		keyHash,
	)
	require.NoError(t, err)

	// Insert a fresh entry with a different key that should survive cleanup.
	freshHash := sha256Hash("fresh-key")
	_, err = q.CheckAndIncrementRateLimit(ctx, freshHash)
	require.NoError(t, err)

	// Run cleanup.
	result, err := q.CleanupOldRateLimits(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.RowsAffected(), "should delete 1 old entry")

	// Verify old entry is gone.
	var oldCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM rate_limits WHERE key_hash = $1", keyHash).Scan(&oldCount)
	require.NoError(t, err)
	assert.Equal(t, 0, oldCount, "old entry should be cleaned up")

	// Verify fresh entry survives.
	var freshCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM rate_limits WHERE key_hash = $1", freshHash).Scan(&freshCount)
	require.NoError(t, err)
	assert.Equal(t, 1, freshCount, "fresh entry should survive cleanup")
}

func TestCleanupOldRateLimits_NothingToClean(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	// No entries — cleanup should be a no-op.
	result, err := q.CleanupOldRateLimits(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(0), result.RowsAffected())
}

// sha256Hash returns the SHA-256 hash of s as a byte slice.
func sha256Hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func TestFindMarkStaleAndEnqueueAlerts_SkipLocked(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "skip-locked@example.com")

	// Create two monitors, both active with trigger_at in the past.
	m1 := createTestMonitor(t, q, user.ID, "skip-locked-1")
	m2 := createTestMonitor(t, q, user.ID, "skip-locked-2")

	_, err := q.RecordHeartbeat(ctx, m1.ApiKey)
	require.NoError(t, err)
	_, err = q.RecordHeartbeat(ctx, m2.ApiKey)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, "UPDATE monitors SET trigger_at = now() - interval '1 minute' WHERE id IN ($1, $2)", m1.ID, m2.ID)
	require.NoError(t, err)

	// Lock m1 in a transaction.
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx) //nolint:errcheck

	_, err = tx.Exec(ctx, "SELECT id FROM monitors WHERE id = $1 FOR UPDATE", m1.ID)
	require.NoError(t, err)

	// FindMarkStaleAndEnqueueAlerts should skip m1 (locked) and only process m2.
	marked, err := q.FindMarkStaleAndEnqueueAlerts(ctx, 100)
	require.NoError(t, err)
	require.Len(t, marked, 1)
	assert.Equal(t, m2.ID, marked[0].ID, "locked monitor should be skipped")

	// m1 should still be active.
	fetched, err := q.GetMonitorByID(ctx, m1.ID)
	require.NoError(t, err)
	assert.Equal(t, "active", fetched.Status, "locked monitor should remain active")
}
