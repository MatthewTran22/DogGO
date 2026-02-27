package sqlc_test

import (
	"context"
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
		_, err := pool.Exec(ctx, "TRUNCATE monitors, user_providers, users CASCADE")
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

func TestGetMonitorByAPIKey(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-getkey@example.com")
	created := createTestMonitor(t, q, user.ID, "api-key-svc")

	fetched, err := q.GetMonitorByAPIKey(ctx, created.ApiKey)
	require.NoError(t, err)

	assert.Equal(t, created.ID, fetched.ID)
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

	// Verify the new key is queryable.
	fetched, err := q.GetMonitorByAPIKey(ctx, newKey)
	require.NoError(t, err)
	assert.Equal(t, created.ID, fetched.ID)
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

func TestGetActiveMonitorsWithPing(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "active-ping@example.com")

	// Create two monitors: one pending (never pinged), one activated via heartbeat.
	pending := createTestMonitor(t, q, user.ID, "pending-svc")
	active := createTestMonitor(t, q, user.ID, "active-svc")

	// Activate the second monitor via heartbeat.
	_, err := q.RecordHeartbeat(ctx, active.ApiKey)
	require.NoError(t, err)

	monitors, err := q.GetActiveMonitorsWithPing(ctx)
	require.NoError(t, err)

	// The active monitor should be returned; the pending one should not.
	var foundActive, foundPending bool
	for _, m := range monitors {
		if m.ID == active.ID {
			foundActive = true
			assert.Equal(t, "active", m.Status)
			assert.True(t, m.LastPingAt.Valid)
		}
		if m.ID == pending.ID {
			foundPending = true
		}
	}
	assert.True(t, foundActive, "expected active monitor %s in results", active.ID)
	assert.False(t, foundPending, "pending monitor %s should not appear in results", pending.ID)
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
	fetched, err := q.GetMonitorByAPIKey(ctx, monitor.ApiKey)
	require.NoError(t, err)
	assert.Equal(t, monitor.ID, fetched.ID)
}

// TestUpdateMonitorStatus tests the IS NULL branch of the TOCTOU guard —
// a newly created monitor has last_ping_at = NULL, so the update should succeed.
func TestUpdateMonitorStatus(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-status@example.com")
	created := createTestMonitor(t, q, user.ID, "status-svc")

	require.NoError(t, q.UpdateMonitorStatus(ctx, sqlc.UpdateMonitorStatusParams{
		ID:     created.ID,
		Status: "down",
	}))

	fetched, err := q.GetMonitorByID(ctx, created.ID)
	require.NoError(t, err)
	assert.Equal(t, "down", fetched.Status)
}

// TestUpdateMonitorStatus_TOCTOUGuard exercises the last_ping_at <= $3 branch.
// It verifies that a stale staleness check cannot overwrite a heartbeat that
// arrived between the query and the status update.
func TestUpdateMonitorStatus_TOCTOUGuard(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-toctou@example.com")

	t.Run("stale update blocked", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "toctou-stale")

		// Record a heartbeat — this sets last_ping_at = now() and status = active.
		updated, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)
		assert.Equal(t, "active", updated.Status)

		// Simulate a stale staleness check: pass a LastPingAt older than the
		// actual heartbeat. The guard (last_ping_at <= $3) should block this.
		staleTime := updated.LastPingAt.Time.Add(-1 * time.Second)
		require.NoError(t, q.UpdateMonitorStatus(ctx, sqlc.UpdateMonitorStatusParams{
			ID:     m.ID,
			Status: "down",
			LastPingAt: pgtype.Timestamptz{
				Time:  staleTime,
				Valid: true,
			},
		}))

		// Status should still be "active" — the stale update was silently ignored.
		fetched, err := q.GetMonitorByID(ctx, m.ID)
		require.NoError(t, err)
		assert.Equal(t, "active", fetched.Status, "stale update should not overwrite a newer heartbeat")
	})

	t.Run("current update succeeds", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "toctou-current")

		// Record a heartbeat.
		updated, err := q.RecordHeartbeat(ctx, m.ApiKey)
		require.NoError(t, err)
		assert.Equal(t, "active", updated.Status)

		// Pass the exact last_ping_at from the heartbeat — the guard should allow this.
		require.NoError(t, q.UpdateMonitorStatus(ctx, sqlc.UpdateMonitorStatusParams{
			ID:     m.ID,
			Status: "down",
			LastPingAt: pgtype.Timestamptz{
				Time:  updated.LastPingAt.Time,
				Valid: true,
			},
		}))

		// Status should now be "down".
		fetched, err := q.GetMonitorByID(ctx, m.ID)
		require.NoError(t, err)
		assert.Equal(t, "down", fetched.Status, "current update should succeed")
	})
}
