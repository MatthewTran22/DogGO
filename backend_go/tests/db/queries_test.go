package dbtests

import (
	"context"
	"fmt"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/recovery"
)

func init() {
	// go test sets cwd to the package dir (backend_go/db/sqlc/), so the
	// repository-root .env is three levels up.
	_ = godotenv.Load("../../../.env")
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
	q, pool := testDB(t)
	startRecovery(t, context.Background(), pool)
	return q, pool
}

// startRecovery takes recovery ownership for the test database and releases
// it when the test ends.
func startRecovery(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *recovery.Manager {
	t.Helper()
	m, err := recovery.Start(ctx, pool, 0)
	require.NoError(t, err)
	t.Cleanup(m.Close)
	return m
}

// processingDownAlert creates a user and monitor and leaves one 'down' alert
// for it in the processing state, as DequeueAlerts would.
func processingDownAlert(t *testing.T, q *sqlc.Queries, email, monitorName string) (sqlc.MonitorsLive, sqlc.AlertQueue) {
	t.Helper()
	ctx := context.Background()
	user := createTestUser(t, q, email)
	m := createTestMonitor(t, q, user.ID, monitorName)
	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{MonitorID: m.ID, AlertType: sqlc.AlertTypeDown})
	require.NoError(t, err)
	dequeued, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1})
	require.NoError(t, err)
	require.Len(t, dequeued, 1)
	return m, alert
}

// countRows runs a SELECT count(*) query and returns the count.
func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}

func testDB(t *testing.T) (*sqlc.Queries, *pgxpool.Pool) {
	t.Helper()

	ctx := context.Background()
	dbURL := databaseURL()

	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		if os.Getenv("DATABASE_URL") != "" {
			t.Fatalf("configured test database unavailable: %v", err)
		}
		t.Skipf("skipping: cannot connect to Postgres: %v", err)
	}

	require.NoError(t, db.RunMigrations(dbURL))
	_, err = pool.Exec(ctx, "TRUNCATE monitoring_runtime, monitoring_gaps")
	require.NoError(t, err)

	t.Cleanup(func() {
		// alert_history has no FK to monitors, so it must be truncated explicitly.
		// monitor_events cascades on monitors delete, but TRUNCATE ... CASCADE
		// handles it transitively via the FK.
		_, err := pool.Exec(ctx, "TRUNCATE alert_history, monitors, user_providers, users CASCADE")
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
func createTestMonitor(t *testing.T, q *sqlc.Queries, userID uuid.UUID, name string) sqlc.MonitorsLive {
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

func viewerID(id uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: id, Valid: true}
}

func recordHeartbeatNow(ctx context.Context, q *sqlc.Queries, apiKey uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
	return q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{
		ApiKey:      apiKey,
		HeartbeatAt: time.Now().UTC(),
	})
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
	assert.False(t, m.IsPublic, "new monitors must be private by default")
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

func TestListMonitorsByUserID_SortCreated(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-created@example.com")
	first := createTestMonitor(t, q, user.ID, "svc-1")
	// Small sleep to ensure created_at ordering is deterministic.
	time.Sleep(10 * time.Millisecond)
	second := createTestMonitor(t, q, user.ID, "svc-2")

	rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
		UserID:     user.ID,
		Sort:       "created",
		PageLimit:  10,
		PageOffset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	// ORDER BY created_at DESC — second should come first.
	assert.Equal(t, second.ID, rows[0].MonitorsLive.ID)
	assert.Equal(t, first.ID, rows[1].MonitorsLive.ID)

	// Window function should report the total count on every row.
	assert.Equal(t, int64(2), rows[0].TotalCount)
	assert.Equal(t, int64(2), rows[1].TotalCount)
}

func TestListMonitorsByUserID_SortName(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-name@example.com")
	createTestMonitor(t, q, user.ID, "charlie")
	createTestMonitor(t, q, user.ID, "alpha")
	createTestMonitor(t, q, user.ID, "bravo")

	rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
		UserID:     user.ID,
		Sort:       "name",
		PageLimit:  10,
		PageOffset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ORDER BY name ASC
	assert.Equal(t, "alpha", rows[0].MonitorsLive.Name)
	assert.Equal(t, "bravo", rows[1].MonitorsLive.Name)
	assert.Equal(t, "charlie", rows[2].MonitorsLive.Name)
	assert.Equal(t, int64(3), rows[0].TotalCount)
}

func TestListMonitorsByUserID_SortStatus(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-list-status@example.com")
	pending := createTestMonitor(t, q, user.ID, "pending-svc")
	// Created before active-svc, so a stored-status sort (where it ties with
	// active-svc, newest first) would put it after active-svc.
	unknown := createTestMonitor(t, q, user.ID, "unknown-svc")
	active := createTestMonitor(t, q, user.ID, "active-svc")
	down := createTestMonitor(t, q, user.ID, "down-svc")

	// Activate the "active" monitor via heartbeat.
	_, err := recordHeartbeatNow(ctx, q, active.ApiKey)
	require.NoError(t, err)

	// Activate and then force "down" status on down-svc.
	_, err = recordHeartbeatNow(ctx, q, down.ApiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", down.ID)
	require.NoError(t, err)

	// unknown-svc: stored active, grace over, inside an unresolved monitoring
	// gap, so its effective status is unknown.
	_, err = recordHeartbeatNow(ctx, q, unknown.ApiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE monitors SET trigger_at = now() - interval '1 minute',
		monitoring_gap_started_at = now() - interval '5 minutes',
		monitoring_gap_ended_at = now() - interval '4 minutes' WHERE id = $1`, unknown.ID)
	require.NoError(t, err)

	rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
		UserID:     user.ID,
		Sort:       "status",
		PageLimit:  10,
		PageOffset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 4)

	// The status users see, needing attention first:
	// down → unknown → active → pending.
	require.Equal(t, "unknown", rows[1].MonitorsLive.EffectiveStatus)
	assert.Equal(t, []uuid.UUID{down.ID, unknown.ID, active.ID, pending.ID},
		[]uuid.UUID{rows[0].MonitorsLive.ID, rows[1].MonitorsLive.ID, rows[2].MonitorsLive.ID, rows[3].MonitorsLive.ID})
}

func TestListMonitorsByUserID_SortCreated_Search(t *testing.T) {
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
			rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
				UserID:     user.ID,
				Sort:       "created",
				PageLimit:  10,
				PageOffset: 0,
				Search:     tt.search,
			})
			require.NoError(t, err)
			assert.Len(t, rows, tt.wantCount)

			if tt.wantCount > 0 {
				assert.Equal(t, int64(tt.wantCount), rows[0].TotalCount, "total_count should reflect filtered count")
			}

			if tt.wantNames != nil {
				names := make(map[string]bool)
				for _, r := range rows {
					names[r.MonitorsLive.Name] = true
				}
				for _, want := range tt.wantNames {
					assert.True(t, names[want], "expected %q in results", want)
				}
			}
		})
	}
}

func TestListMonitorsByUserID_SortName_SearchAndSort(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-name-search@example.com")
	createTestMonitor(t, q, user.ID, "alpha-api")
	createTestMonitor(t, q, user.ID, "bravo-api")
	createTestMonitor(t, q, user.ID, "charlie-db")

	// Search for "api" with name sort — should return alpha-api, bravo-api in A-Z order.
	rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
		UserID:     user.ID,
		Sort:       "name",
		PageLimit:  10,
		PageOffset: 0,
		Search:     "api",
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	assert.Equal(t, "alpha-api", rows[0].MonitorsLive.Name)
	assert.Equal(t, "bravo-api", rows[1].MonitorsLive.Name)
	assert.Equal(t, int64(2), rows[0].TotalCount)
}

func TestListMonitorsByUserID_SortCreated_Tiebreaker(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-tiebreaker@example.com")
	first := createTestMonitor(t, q, user.ID, "svc-a")
	time.Sleep(10 * time.Millisecond)
	second := createTestMonitor(t, q, user.ID, "svc-b")
	time.Sleep(10 * time.Millisecond)
	third := createTestMonitor(t, q, user.ID, "svc-c")

	rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
		UserID:     user.ID,
		Sort:       "created",
		PageLimit:  10,
		PageOffset: 0,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// ORDER BY created_at DESC — newest first.
	assert.Equal(t, third.ID, rows[0].MonitorsLive.ID)
	assert.Equal(t, second.ID, rows[1].MonitorsLive.ID)
	assert.Equal(t, first.ID, rows[2].MonitorsLive.ID)
}

func TestListMonitorsByUserID_SortCreated_SpecialCharSearch(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-special@example.com")
	createTestMonitor(t, q, user.ID, "normal-svc")
	pctMon := createTestMonitor(t, q, user.ID, "100%-uptime")
	underMon := createTestMonitor(t, q, user.ID, "prod_db")

	t.Run("percent literal", func(t *testing.T) {
		// Search for "%" — should only match "100%-uptime", not everything.
		rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
			UserID:     user.ID,
			Sort:       "created",
			PageLimit:  10,
			PageOffset: 0,
			Search:     `\%`,
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, pctMon.ID, rows[0].MonitorsLive.ID)
	})

	t.Run("underscore literal", func(t *testing.T) {
		// Search for "_" — should only match "prod_db", not single-char wildcards.
		rows, err := q.ListMonitorsByUserID(ctx, sqlc.ListMonitorsByUserIDParams{
			UserID:     user.ID,
			Sort:       "created",
			PageLimit:  10,
			PageOffset: 0,
			Search:     `\_`,
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, underMon.ID, rows[0].MonitorsLive.ID)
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

// interval_sec * grace_period used to be computed in 32-bit INTEGER before
// LEAST applied the 1-hour grace cap, so a large interval made every heartbeat
// and every edit fail with "integer out of range". The API now rejects such
// values, but rows stored before that limit must keep working.
func TestDeadlineMathHandlesOversizedIntervals(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "mon-overflow@example.com")
	m := createTestMonitor(t, q, user.ID, "hb-overflow")

	const interval = 100_000_000 // ~3.2 years; × 30 exceeds int32
	_, err := pool.Exec(ctx, "UPDATE monitors SET interval_sec = $1, grace_period = 30 WHERE id = $2", interval, m.ID)
	require.NoError(t, err)

	heartbeatAt := time.Now().UTC().Truncate(time.Microsecond)
	_, err = q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{ApiKey: m.ApiKey, HeartbeatAt: heartbeatAt})
	require.NoError(t, err, "heartbeat must not overflow")

	var triggerAt time.Time
	require.NoError(t, pool.QueryRow(ctx, "SELECT trigger_at FROM monitors WHERE id = $1", m.ID).Scan(&triggerAt))
	want := heartbeatAt.Add(interval*time.Second + time.Hour) // grace capped at 1h
	assert.True(t, want.Equal(triggerAt), "trigger_at = %v, want %v", triggerAt, want)

	updated, err := q.UpdateMonitor(ctx, sqlc.UpdateMonitorParams{
		ID:          m.ID,
		Name:        "hb-overflow",
		IntervalSec: math.MaxInt32,
		GracePeriod: 3,
		NotifyEmail: true,
		UserID:      user.ID,
	})
	require.NoError(t, err, "update must not overflow")
	want = heartbeatAt.Add(math.MaxInt32*time.Second + time.Hour)
	assert.True(t, want.Equal(updated.TriggerAt.Time), "trigger_at = %v, want %v", updated.TriggerAt.Time, want)
}

func TestRecordHeartbeat(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "mon-heartbeat@example.com")

	t.Run("pending to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-pending")

		assert.Equal(t, "pending", m.Status)
		assert.False(t, m.LastPingAt.Valid)

		heartbeatAt := time.Now().UTC().Truncate(time.Microsecond)
		row, err := q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{
			ApiKey:      m.ApiKey,
			HeartbeatAt: heartbeatAt,
		})
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status)
		assert.True(t, row.LastPingAt.Valid)
		assert.True(t, heartbeatAt.Equal(row.LastPingAt.Time), "database must preserve the server receive time")
		assert.Equal(t, "pending", row.PreviousStatus, "previous_status should capture the pre-update status")
	})

	t.Run("down to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-down")

		// Activate via heartbeat, then force status to "down".
		_, err := recordHeartbeatNow(ctx, q, m.ApiKey)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", m.ID)
		require.NoError(t, err)

		row, err := recordHeartbeatNow(ctx, q, m.ApiKey)
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status, "down monitor should transition to active")
		assert.Equal(t, "down", row.PreviousStatus, "previous_status should be 'down' for recovery detection")

		var recoveryAlerts int
		require.NoError(t, pool.QueryRow(ctx,
			"SELECT count(*) FROM alert_queue WHERE monitor_id = $1 AND alert_type = 'recovery'",
			m.ID,
		).Scan(&recoveryAlerts))
		assert.Equal(t, 1, recoveryAlerts, "down -> active must enqueue exactly one recovery alert")
	})

	t.Run("active to active", func(t *testing.T) {
		m := createTestMonitor(t, q, user.ID, "hb-active")

		// First heartbeat: pending → active.
		_, err := recordHeartbeatNow(ctx, q, m.ApiKey)
		require.NoError(t, err)

		// Second heartbeat: active → active.
		row, err := recordHeartbeatNow(ctx, q, m.ApiKey)
		require.NoError(t, err)

		assert.Equal(t, "active", row.Status, "status should remain active")
		assert.Equal(t, "active", row.PreviousStatus, "previous_status should be 'active' (no recovery alert)")
	})
}

// A failed recovery enqueue must roll back the heartbeat for a later retry.
func TestRecordHeartbeat_RecoveryEnqueueIsAtomic(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "recovery-atomic@example.com")
	monitor := createTestMonitor(t, q, user.ID, "recovery-atomic")

	_, err := recordHeartbeatNow(ctx, q, monitor.ApiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", monitor.ID)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		CREATE FUNCTION reject_recovery_alert_for_test() RETURNS trigger AS $$
		BEGIN
			IF NEW.alert_type = 'recovery' THEN
				RAISE EXCEPTION 'simulated recovery queue failure';
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;

		CREATE TRIGGER reject_recovery_alert_for_test
		BEFORE INSERT ON alert_queue
		FOR EACH ROW EXECUTE FUNCTION reject_recovery_alert_for_test();
	`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP TRIGGER IF EXISTS reject_recovery_alert_for_test ON alert_queue")
		_, _ = pool.Exec(context.Background(), "DROP FUNCTION IF EXISTS reject_recovery_alert_for_test()")
	})

	recoveryAt := time.Now().UTC().Truncate(time.Microsecond)
	recoveryParams := sqlc.RecordHeartbeatParams{
		ApiKey:      monitor.ApiKey,
		HeartbeatAt: recoveryAt,
	}
	_, err = q.RecordHeartbeat(ctx, recoveryParams)
	require.Error(t, err, "recovery enqueue failure must fail the heartbeat transaction")

	var status string
	require.NoError(t, pool.QueryRow(ctx, "SELECT status FROM monitors WHERE id = $1", monitor.ID).Scan(&status))
	assert.Equal(t, "down", status, "failed recovery enqueue must roll back the status transition")

	status, err = q.GetMonitorStatusByAPIKey(ctx, monitor.ApiKey)
	require.NoError(t, err)
	assert.Equal(t, sqlc.MonitorStatusDown, status, "the handler must be able to identify the rolled-back recovery path")

	var recoveryAlerts int
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT count(*) FROM alert_queue WHERE monitor_id = $1 AND alert_type = 'recovery'",
		monitor.ID,
	).Scan(&recoveryAlerts))
	assert.Zero(t, recoveryAlerts)

	_, err = pool.Exec(ctx, "DROP TRIGGER reject_recovery_alert_for_test ON alert_queue")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "DROP FUNCTION reject_recovery_alert_for_test()")
	require.NoError(t, err)

	row, err := q.RecordHeartbeat(ctx, recoveryParams)
	require.NoError(t, err)
	assert.Equal(t, "down", row.PreviousStatus)
	assert.Equal(t, "active", row.Status)
	assert.True(t, recoveryAt.Equal(row.LastPingAt.Time), "a successful retry must preserve the original heartbeat time")

	require.NoError(t, pool.QueryRow(ctx,
		"SELECT count(*) FROM alert_queue WHERE monitor_id = $1 AND alert_type = 'recovery'",
		monitor.ID,
	).Scan(&recoveryAlerts))
	assert.Equal(t, 1, recoveryAlerts, "a later heartbeat must retry and durably enqueue recovery")
}

func TestRecordHeartbeat_ConcurrentRecoveryEnqueuesOnce(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "recovery-concurrent@example.com")
	monitor := createTestMonitor(t, q, user.ID, "recovery-concurrent")
	_, err := recordHeartbeatNow(ctx, q, monitor.ApiKey)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE monitors SET status = 'down' WHERE id = $1", monitor.ID)
	require.NoError(t, err)

	const heartbeats = 10
	errs := make(chan error, heartbeats)
	var wg sync.WaitGroup
	wg.Add(heartbeats)
	for range heartbeats {
		go func() {
			defer wg.Done()
			_, heartbeatErr := recordHeartbeatNow(context.Background(), q, monitor.ApiKey)
			errs <- heartbeatErr
		}()
	}
	wg.Wait()
	close(errs)

	for heartbeatErr := range errs {
		require.NoError(t, heartbeatErr)
	}

	var recoveryAlerts int
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT count(*) FROM alert_queue WHERE monitor_id = $1 AND alert_type = 'recovery'",
		monitor.ID,
	).Scan(&recoveryAlerts))
	assert.Equal(t, 1, recoveryAlerts, "concurrent heartbeats must enqueue one recovery alert")
	var recoveryEvents int
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT count(*) FROM monitor_events WHERE monitor_id = $1 AND event_type = 'recovery'",
		monitor.ID,
	).Scan(&recoveryEvents))
	assert.Equal(t, 1, recoveryEvents, "concurrent heartbeats must record one recovery event")
}

// TestRecordHeartbeat_TriggerAt verifies the trigger_at formula:
//
//	trigger_at = last_ping_at + interval_sec + LEAST(interval_sec * grace_period, 3600)
//
// The grace portion is capped at 1 hour to prevent excessive wait times on
// long-interval monitors (e.g. a 24h interval with grace=3 used to wait 96h).
func TestRecordHeartbeat_TriggerAt(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "mon-trigger@example.com")

	cases := []struct {
		name         string
		intervalSec  int32
		gracePeriod  int32
		expectedWait time.Duration
	}{
		{"short interval, cap not hit", 60, 3, 240 * time.Second},
		{"long interval, cap hits at 1h grace", 86400, 3, 25 * time.Hour},
		{"interval=1h, grace=1, cap exactly equals grace portion", 3600, 1, 2 * time.Hour},
		{"30m interval, grace=3, cap kicks in", 1800, 3, 1*time.Hour + 30*time.Minute},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
				UserID:      user.ID,
				Name:        tc.name,
				IntervalSec: tc.intervalSec,
				GracePeriod: tc.gracePeriod,
				NotifyEmail: true,
			})
			require.NoError(t, err)

			heartbeatAt := time.Now().UTC().Truncate(time.Microsecond)
			row, err := q.RecordHeartbeat(ctx, sqlc.RecordHeartbeatParams{
				ApiKey:      m.ApiKey,
				HeartbeatAt: heartbeatAt,
			})
			require.NoError(t, err)
			require.True(t, row.TriggerAt.Valid)
			require.True(t, row.LastPingAt.Valid)
			assert.True(t, heartbeatAt.Equal(row.LastPingAt.Time))

			actualWait := row.TriggerAt.Time.Sub(row.LastPingAt.Time)
			assert.Equal(t, tc.expectedWait, actualWait,
				"interval=%ds grace=%d expected wait=%s, got %s",
				tc.intervalSec, tc.gracePeriod, tc.expectedWait, actualWait)
		})
	}
}

// TestUpdateMonitor_TriggerAt verifies that UpdateMonitor recomputes trigger_at
// using the same capped formula when the monitor is active and has a last_ping_at.
func TestUpdateMonitor_TriggerAt(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "mon-update-trigger@example.com")

	cases := []struct {
		name         string
		intervalSec  int32
		gracePeriod  int32
		expectedWait time.Duration
	}{
		{"short interval, cap not hit", 120, 2, 360 * time.Second},
		{"long interval, cap hits at 1h grace", 86400, 5, 25 * time.Hour},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := createTestMonitor(t, q, user.ID, tc.name)
			// Activate via heartbeat so last_ping_at is set and the CASE branch fires.
			_, err := recordHeartbeatNow(ctx, q, m.ApiKey)
			require.NoError(t, err)

			updated, err := q.UpdateMonitor(ctx, sqlc.UpdateMonitorParams{
				ID:          m.ID,
				Name:        m.Name,
				IntervalSec: tc.intervalSec,
				GracePeriod: tc.gracePeriod,
				NotifyEmail: true,
				UserID:      user.ID,
			})
			require.NoError(t, err)
			require.True(t, updated.TriggerAt.Valid)
			require.True(t, updated.LastPingAt.Valid)

			actualWait := updated.TriggerAt.Time.Sub(updated.LastPingAt.Time)
			assert.InDelta(t, tc.expectedWait.Seconds(), actualWait.Seconds(), 1.0,
				"interval=%ds grace=%d expected wait=%s, got %s",
				tc.intervalSec, tc.gracePeriod, tc.expectedWait, actualWait)
		})
	}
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
	assert.Equal(t, sqlc.ChannelResults{}, alert.ChannelResults, "channel_results defaults to {}")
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
		dequeued, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 2})
		require.NoError(t, err)
		assert.Len(t, dequeued, 2)
		for _, a := range dequeued {
			assert.Equal(t, "processing", a.Status)
		}

		// Dequeue remaining.
		remaining, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 10})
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
		dequeued, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 10})
		require.NoError(t, err)
		for _, a := range dequeued {
			assert.NotEqual(t, alert.ID, a.ID, "locked alert should be skipped by SKIP LOCKED")
		}
	})
}

func TestDequeueAlerts_ExcludesRetriesForOneTick(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	m, stuck := processingDownAlert(t, q, "tick-retries@example.com", "tick-retries")
	enqueue := func() sqlc.AlertQueue {
		alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{MonitorID: m.ID, AlertType: sqlc.AlertTypeDown})
		require.NoError(t, err)
		return alert
	}
	old := enqueue()
	later := enqueue()
	_, err := pool.Exec(ctx, "UPDATE alert_queue SET processed_at = now() - interval '10 minutes' WHERE id = $1", stuck.ID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE alert_queue SET created_at = now() - interval '1 minute' WHERE id = $1", old.ID)
	require.NoError(t, err)

	recovered, err := q.ClaimStaleProcessing(ctx, 10)
	require.NoError(t, err)
	require.Len(t, recovered, 1)
	require.Equal(t, stuck.ID, recovered[0].ID)
	retry := func(id uuid.UUID) {
		rows, err := q.RetryAlert(ctx, sqlc.RetryAlertParams{
			ID:                id,
			ChannelsCompleted: "email",
			ChannelResults:    sqlc.ChannelResults{"email": "sent", "discord": "transient", "slack": "permanent"},
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), rows)
	}
	retry(stuck.ID)

	first, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1, ExcludedIds: []uuid.UUID{stuck.ID}})
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, old.ID, first[0].ID)
	retry(old.ID)

	excluded := []uuid.UUID{stuck.ID, old.ID}
	next, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1, ExcludedIds: excluded})
	require.NoError(t, err)
	require.Len(t, next, 1)
	require.Equal(t, later.ID, next[0].ID)
	assert.Equal(t, 2, countRows(t, pool, "SELECT count(*) FROM alert_queue WHERE status = 'pending' AND processed_at IS NULL"))

	fresh, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 10, ExcludedIds: []uuid.UUID{}})
	require.NoError(t, err)
	require.Len(t, fresh, 2)
	assert.ElementsMatch(t, excluded, []uuid.UUID{fresh[0].ID, fresh[1].ID})
	for _, alert := range fresh {
		assert.Equal(t, "processing", alert.Status)
		assert.Equal(t, int32(1), alert.RetryCount)
		assert.Equal(t, "email", alert.ChannelsCompleted)
		assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "transient", "slack": "permanent"}, alert.ChannelResults)
	}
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
	dequeued, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1})
	require.NoError(t, err)
	require.Len(t, dequeued, 1)
	assert.Equal(t, alert.ID, dequeued[0].ID)

	// Complete the alert.
	rowsAffected, err := q.CompleteAlert(ctx, sqlc.CompleteAlertParams{
		ID:             alert.ID,
		ErrorDetail:    pgtype.Text{String: "slack (permanent): slack API error: channel_not_found", Valid: true},
		ChannelResults: sqlc.ChannelResults{"email": "sent", "slack": "permanent"},
	})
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

	var results sqlc.ChannelResults
	var detail pgtype.Text
	require.NoError(t, pool.QueryRow(ctx, "SELECT channel_results, error_detail FROM alert_history WHERE id = $1", alert.ID).Scan(&results, &detail))
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "slack": "permanent"}, results, "channel_results must survive archival")
	assert.Equal(t, "slack (permanent): slack API error: channel_not_found", detail.String)

	// A second transition finds nothing to move.
	rowsAffected, err = q.CompleteAlert(ctx, sqlc.CompleteAlertParams{ID: alert.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(0), rowsAffected)
}

// Transitions only leave processing: a pending alert (not yet dequeued) is
// not moved by any of them.
func TestAlertTransitionsRequireProcessing(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "pending-only@example.com")
	m := createTestMonitor(t, q, user.ID, "pending-only-svc")
	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{MonitorID: m.ID, AlertType: sqlc.AlertTypeDown})
	require.NoError(t, err)

	n, err := q.CompleteAlert(ctx, sqlc.CompleteAlertParams{ID: alert.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)
	n, err = q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{ID: alert.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)
	n, err = q.RetryAlert(ctx, sqlc.RetryAlertParams{ID: alert.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(0), n)

	assert.Equal(t, 1, countRows(t, pool, "SELECT count(*) FROM alert_queue WHERE id = $1 AND status = 'pending' AND retry_count = 0", alert.ID))
	assert.Equal(t, 0, countRows(t, pool, "SELECT count(*) FROM alert_history WHERE id = $1", alert.ID))
}

func TestRetryAlert(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	_, alert := processingDownAlert(t, q, "retry@example.com", "retry-svc")

	// Retry the alert.
	n, err := q.RetryAlert(ctx, sqlc.RetryAlertParams{
		ID:                alert.ID,
		ErrorDetail:       pgtype.Text{String: "connection refused", Valid: true},
		ChannelResults:    sqlc.ChannelResults{"email": "sent", "discord": "transient"},
		ChannelsCompleted: "email",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)

	// Verify retry_count incremented, status reset to pending, error_detail,
	// channel_results and the legacy channels_completed stored.
	var status, channelsCompleted string
	var retryCount int32
	var errorDetail pgtype.Text
	var results sqlc.ChannelResults
	var processedAt pgtype.Timestamptz
	err = pool.QueryRow(ctx,
		"SELECT status, retry_count, error_detail, channel_results, channels_completed, processed_at FROM alert_queue WHERE id = $1",
		alert.ID,
	).Scan(&status, &retryCount, &errorDetail, &results, &channelsCompleted, &processedAt)
	require.NoError(t, err)
	assert.Equal(t, "pending", status)
	assert.Equal(t, int32(1), retryCount)
	assert.True(t, errorDetail.Valid)
	assert.Equal(t, "connection refused", errorDetail.String)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "transient"}, results)
	assert.Equal(t, "email", channelsCompleted)
	assert.False(t, processedAt.Valid, "processed_at is cleared")

	// The next dequeue returns the stored outcomes.
	dequeued, err := q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1})
	require.NoError(t, err)
	require.Len(t, dequeued, 1)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent", "discord": "transient"}, dequeued[0].ChannelResults)
}

func TestFailAlertFinal(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	_, alert := processingDownAlert(t, q, "fail@example.com", "fail-svc")

	// Permanently fail the alert.
	rowsAffected, err := q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{
		ID:             alert.ID,
		ErrorDetail:    pgtype.Text{String: "all channels exhausted", Valid: true},
		ChannelResults: sqlc.ChannelResults{"discord": "unavailable"},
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

	var results sqlc.ChannelResults
	require.NoError(t, pool.QueryRow(ctx, "SELECT channel_results FROM alert_history WHERE id = $1", alert.ID).Scan(&results))
	assert.Equal(t, sqlc.ChannelResults{"discord": "unavailable"}, results, "channel_results must survive archival")
}

// A nil ChannelResults is stored as {}, not JSON null (the column is NOT NULL
// and its domain requires an object).
func TestFailAlertFinal_NilChannelResultsStoredAsEmptyObject(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	_, alert := processingDownAlert(t, q, "fail-nil@example.com", "fail-nil-svc")
	n, err := q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{ID: alert.ID})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	assert.Equal(t, 1, countRows(t, pool, "SELECT count(*) FROM alert_history WHERE id = $1 AND channel_results = '{}'::jsonb AND error_detail IS NULL", alert.ID))
}

// alert_queue holds only in-flight alerts since 000020; terminal states live
// in alert_history.
func TestAlertQueueStatusCheckNarrowed(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "status-check@example.com")
	m := createTestMonitor(t, q, user.ID, "status-check-svc")
	for _, ok := range []string{"pending", "processing"} {
		_, err := pool.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, status) VALUES ($1, 'down', $2)", m.ID, ok)
		assert.NoError(t, err, ok)
	}
	for _, bad := range []string{"completed", "failed"} {
		_, err := pool.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, status) VALUES ($1, 'down', $2)", m.ID, bad)
		assert.Error(t, err, "%s must be rejected in alert_queue", bad)
	}
	_, err := pool.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, channel_results) VALUES ($1, 'down', '[]')", m.ID)
	assert.Error(t, err, "channel_results must be a JSON object")
}

// The channel_results domain only admits the four sqlc.ChannelOutcome values,
// on both tables and through the generated queries.
func TestChannelResultsDomainRejectsUnknownOutcomes(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "outcome-check@example.com")
	m := createTestMonitor(t, q, user.ID, "outcome-check-svc")

	good := `{"email":"sent","discord":"transient","slack":"permanent","x":"unavailable"}`
	_, err := pool.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, channel_results) VALUES ($1, 'down', $2)", m.ID, good)
	require.NoError(t, err, "all four outcomes are accepted")
	for _, bad := range []string{
		`{"email":"bogus"}`,
		`{"email":"Sent"}`,
		`{"email":1}`,
		`{"email":null}`,
		`{"email":["sent"]}`,
		`{"email":{"a":"sent"}}`,
		`{"email":"sent","slack":"nope"}`,
	} {
		_, err := pool.Exec(ctx, "INSERT INTO alert_queue (monitor_id, alert_type, channel_results) VALUES ($1, 'down', $2)", m.ID, bad)
		assert.Error(t, err, "alert_queue must reject %s", bad)
		_, err = pool.Exec(ctx, "INSERT INTO alert_history (id, monitor_id, alert_type, status, created_at, channel_results) VALUES (gen_random_uuid(), $1, 'down', 'failed', now(), $2)", m.ID, bad)
		assert.Error(t, err, "alert_history must reject %s", bad)
	}

	_, alert := processingDownAlert(t, q, "outcome-check-2@example.com", "outcome-check-2-svc")
	_, err = q.RetryAlert(ctx, sqlc.RetryAlertParams{ID: alert.ID, ChannelResults: sqlc.ChannelResults{"email": "bogus"}})
	assert.Error(t, err, "generated queries hit the same CHECK")
}

// ClaimStaleProcessing claims only alerts stuck in processing past the
// threshold, leaves them processing with a fresh processed_at, and does not
// claim them again until the threshold passes once more.
func TestClaimStaleProcessing(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	_, stuck := processingDownAlert(t, q, "stale-claim@example.com", "stale-claim-svc")
	_, fresh := processingDownAlert(t, q, "fresh-claim@example.com", "fresh-claim-svc")

	// DequeueAlerts sets processed_at = now(); backdate only the stuck one.
	_, err := pool.Exec(ctx,
		"UPDATE alert_queue SET processed_at = now() - interval '10 minutes', channel_results = '{\"email\":\"sent\"}' WHERE id = $1",
		stuck.ID,
	)
	require.NoError(t, err)

	claimed, err := q.ClaimStaleProcessing(ctx, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, stuck.ID, claimed[0].ID)
	assert.Equal(t, "processing", claimed[0].Status)
	assert.Equal(t, sqlc.ChannelResults{"email": "sent"}, claimed[0].ChannelResults)
	assert.WithinDuration(t, time.Now(), claimed[0].ProcessedAt.Time, time.Minute, "claim refreshes processed_at")
	assert.NotEqual(t, fresh.ID, claimed[0].ID)

	again, err := q.ClaimStaleProcessing(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, again, "a claimed alert is not claimed again before the threshold")
}

func TestFindMarkStaleAndEnqueueAlerts(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "stale-mark@example.com")
	m := createTestMonitor(t, q, user.ID, "stale-mark-svc")

	// Activate the monitor via heartbeat so status='active' and trigger_at is set.
	_, err := recordHeartbeatNow(ctx, q, m.ApiKey)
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
// Monitor Events
// ---------------------------------------------------------------------------

func TestInsertAndListMonitorEvents(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "events-list@example.com")
	m := createTestMonitor(t, q, user.ID, "events-svc")

	// Insert three events.
	for _, et := range []string{"first_ping", "down", "recovery"} {
		require.NoError(t, q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
			MonitorID: m.ID,
			EventType: et,
		}))
		// Small sleep so occurred_at differs and ORDER BY is deterministic.
		time.Sleep(2 * time.Millisecond)
	}

	rows, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	// Newest first: recovery → down → first_ping
	assert.Equal(t, "recovery", rows[0].EventType)
	assert.Equal(t, "down", rows[1].EventType)
	assert.Equal(t, "first_ping", rows[2].EventType)
}

func TestListMonitorEvents_OwnershipScoping(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "events-owner@example.com")
	other := createTestUser(t, q, "events-other@example.com")
	m := createTestMonitor(t, q, owner.ID, "owned-events")

	require.NoError(t, q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID: m.ID,
		EventType: "first_ping",
	}))

	// Other user trying to list should get zero rows — JOIN filters them out.
	rows, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(other.ID),
		LimitCount:   10,
	})
	require.NoError(t, err)
	assert.Empty(t, rows, "non-owner should see no events")

	_, err = q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{
		ID: m.ID, UserID: owner.ID, IsPublic: true,
	})
	require.NoError(t, err)

	rows, err = q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID: m.ID, ViewerUserID: viewerID(other.ID), LimitCount: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "non-owner should see events after public access is enabled")

	rows, err = q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID: m.ID, LimitCount: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1, "anonymous viewer should see events after public access is enabled")
}

func TestListMonitorEvents_BeforeCursor(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "events-cursor@example.com")
	m := createTestMonitor(t, q, user.ID, "cursor-svc")

	// Insert 3 events at known timestamps so the cursor test is deterministic.
	// Truncate to microseconds — Postgres timestamptz is μs precision, so a
	// nanosecond-precision Go time would not round-trip equal.
	now := time.Now().UTC().Truncate(time.Microsecond)
	tA := now.Add(-3 * time.Hour)
	tB := now.Add(-2 * time.Hour)
	tC := now.Add(-1 * time.Hour)
	for _, ts := range []time.Time{tA, tB, tC} {
		_, err := pool.Exec(ctx,
			"INSERT INTO monitor_events (monitor_id, event_type, occurred_at) VALUES ($1, 'first_ping', $2)",
			m.ID, ts,
		)
		require.NoError(t, err)
	}

	// Page 1: limit=2 returns the two newest (tC, tB).
	page1, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   2,
	})
	require.NoError(t, err)
	require.Len(t, page1, 2)
	assert.True(t, page1[0].OccurredAt.Equal(tC))
	assert.True(t, page1[1].OccurredAt.Equal(tB))

	// Page 2: cursor at the page-1 boundary returns the older one (tA).
	page2, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   2,
		Before:       pgtype.Timestamptz{Time: page1[1].OccurredAt, Valid: true},
		BeforeID:     pgtype.UUID{Bytes: page1[1].ID, Valid: true},
	})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.True(t, page2[0].OccurredAt.Equal(tA))
}

// Regression for the bug Viet flagged: when two events share the same
// occurred_at, the page boundary used to silently drop the row whose
// occurred_at equalled the cursor. The (occurred_at, id) tuple cursor must
// page through every row exactly once.
func TestListMonitorEvents_BeforeCursor_SameOccurredAt(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "events-cursor-tie@example.com")
	m := createTestMonitor(t, q, user.ID, "cursor-tie-svc")

	now := time.Now().UTC().Truncate(time.Microsecond)
	tA := now.Add(-3 * time.Hour)
	tShared := now.Add(-1 * time.Hour) // two rows at this exact timestamp

	// Order matters less than the timestamp values; the query orders by id DESC
	// as the tiebreaker, so we let Postgres assign ids and read them back.
	for _, ts := range []time.Time{tA, tShared, tShared} {
		_, err := pool.Exec(ctx,
			"INSERT INTO monitor_events (monitor_id, event_type, occurred_at) VALUES ($1, 'first_ping', $2)",
			m.ID, ts,
		)
		require.NoError(t, err)
	}

	// Page 1 (limit=2) must return both tShared rows (the two newest), ordered
	// by id DESC for the tiebreak.
	page1, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   2,
	})
	require.NoError(t, err)
	require.Len(t, page1, 2)
	assert.True(t, page1[0].OccurredAt.Equal(tShared))
	assert.True(t, page1[1].OccurredAt.Equal(tShared))
	// id-DESC tiebreak: greater id appears first.
	assert.Greater(t, page1[0].ID.String(), page1[1].ID.String())

	// Page 2 advances the cursor at the tShared boundary. With only `before`
	// (timestamp), the second tShared row would be dropped — pre-fix bug.
	// With `(before, before_id)` we correctly get tA next.
	page2, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   2,
		Before:       pgtype.Timestamptz{Time: page1[1].OccurredAt, Valid: true},
		BeforeID:     pgtype.UUID{Bytes: page1[1].ID, Valid: true},
	})
	require.NoError(t, err)
	require.Len(t, page2, 1, "the older single row must surface; tied tShared rows must not be skipped")
	assert.True(t, page2[0].OccurredAt.Equal(tA))

	// Walk all 3 rows page-by-page (limit=1) to prove no duplicates and no drops.
	var seen []sqlc.ListMonitorEventsRow
	var beforeTS pgtype.Timestamptz
	var beforeID pgtype.UUID
	for i := 0; i < 4; i++ { // hard cap to avoid infinite loop on a regression
		page, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
			MonitorID:    m.ID,
			ViewerUserID: viewerID(user.ID),
			LimitCount:   1,
			Before:       beforeTS,
			BeforeID:     beforeID,
		})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		seen = append(seen, page[0])
		beforeTS = pgtype.Timestamptz{Time: page[0].OccurredAt, Valid: true}
		beforeID = pgtype.UUID{Bytes: page[0].ID, Valid: true}
	}
	require.Len(t, seen, 3, "every row must appear exactly once when paging through")
	ids := map[uuid.UUID]struct{}{}
	for _, r := range seen {
		ids[r.ID] = struct{}{}
	}
	assert.Len(t, ids, 3, "no duplicates across pages")
}

func TestMonitorEvents_CascadeOnMonitorDelete(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "events-cascade@example.com")
	m := createTestMonitor(t, q, user.ID, "cascade-svc")

	require.NoError(t, q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID: m.ID,
		EventType: "first_ping",
	}))

	// Delete the monitor; the event should be gone via ON DELETE CASCADE.
	_, err := q.DeleteMonitor(ctx, sqlc.DeleteMonitorParams{ID: m.ID, UserID: user.ID})
	require.NoError(t, err)

	var n int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM monitor_events WHERE monitor_id = $1", m.ID).Scan(&n)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "events should cascade-delete with their monitor")
}

func TestBatchInsertDownEvents(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "events-batch@example.com")
	m1 := createTestMonitor(t, q, user.ID, "batch-1")
	m2 := createTestMonitor(t, q, user.ID, "batch-2")

	require.NoError(t, q.BatchInsertDownEvents(ctx, []uuid.UUID{m1.ID, m2.ID}))

	rows1, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID: m1.ID, ViewerUserID: viewerID(user.ID), LimitCount: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows1, 1)
	assert.Equal(t, "down", rows1[0].EventType)

	rows2, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID: m2.ID, ViewerUserID: viewerID(user.ID), LimitCount: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows2, 1)
	assert.Equal(t, "down", rows2[0].EventType)
}

func TestBatchInsertDownEvents_EmptySlice(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	// Empty slice should be a no-op, not an error.
	require.NoError(t, q.BatchInsertDownEvents(ctx, nil))
	require.NoError(t, q.BatchInsertDownEvents(ctx, []uuid.UUID{}))
}

func TestFindMarkStaleAndEnqueueAlerts_SkipLocked(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "skip-locked@example.com")

	// Create two monitors, both active with trigger_at in the past.
	m1 := createTestMonitor(t, q, user.ID, "skip-locked-1")
	m2 := createTestMonitor(t, q, user.ID, "skip-locked-2")

	_, err := recordHeartbeatNow(ctx, q, m1.ApiKey)
	require.NoError(t, err)
	_, err = recordHeartbeatNow(ctx, q, m2.ApiKey)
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

func TestMonitorPublicAccessLifecycleAndOwnership(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "public-access-owner@example.com")
	otherUser := createTestUser(t, q, "public-access-other@example.com")
	monitor := createTestMonitor(t, q, owner.ID, "public-service")
	originalAPIKey := monitor.ApiKey

	settings, err := q.GetPublicAccessSettings(ctx, sqlc.GetPublicAccessSettingsParams{
		ID: monitor.ID, UserID: owner.ID,
	})
	require.NoError(t, err)
	assert.False(t, settings, "new monitors must be private by default")

	_, err = q.GetPublicAccessSettings(ctx, sqlc.GetPublicAccessSettingsParams{
		ID: monitor.ID, UserID: otherUser.ID,
	})
	assert.ErrorIs(t, err, pgx.ErrNoRows, "another user must not read public-access settings")

	ownerPage, err := q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{
		ID: monitor.ID, ViewerUserID: viewerID(owner.ID),
	})
	require.NoError(t, err)
	assert.True(t, ownerPage.IsOwner.Valid && ownerPage.IsOwner.Bool)
	assert.Equal(t, monitor.Name, ownerPage.Name)
	assert.Equal(t, "pending", ownerPage.EffectiveStatus)
	assert.False(t, ownerPage.DueAt.Valid, "no heartbeat yet: no countdown")
	assert.False(t, ownerPage.DeadlineAt.Valid)

	_, err = q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{ID: monitor.ID})
	assert.ErrorIs(t, err, pgx.ErrNoRows, "anonymous viewers must not read a private monitor")
	_, err = q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{
		ID: monitor.ID, ViewerUserID: viewerID(otherUser.ID),
	})
	assert.ErrorIs(t, err, pgx.ErrNoRows, "non-owners must not read a private monitor")

	enabled, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{
		ID: monitor.ID, UserID: owner.ID, IsPublic: true,
	})
	require.NoError(t, err)
	assert.True(t, enabled)

	publicMonitor, err := q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{ID: monitor.ID})
	require.NoError(t, err)
	assert.Equal(t, monitor.ID, publicMonitor.ID)
	assert.Equal(t, monitor.Name, publicMonitor.Name)
	assert.Equal(t, sqlc.MonitorStatusPending, publicMonitor.EffectiveStatus)
	assert.False(t, publicMonitor.LastPingAt.Valid)
	assert.False(t, publicMonitor.IsOwner.Valid && publicMonitor.IsOwner.Bool)
	assert.WithinDuration(t, time.Now().UTC(), publicMonitor.ObservedAt, 5*time.Second)

	nonOwnerPage, err := q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{
		ID: monitor.ID, ViewerUserID: viewerID(otherUser.ID),
	})
	require.NoError(t, err)
	assert.False(t, nonOwnerPage.IsOwner.Valid && nonOwnerPage.IsOwner.Bool)

	newAPIKey, err := q.RotateAPIKey(ctx, sqlc.RotateAPIKeyParams{ID: monitor.ID, UserID: owner.ID})
	require.NoError(t, err)
	assert.NotEqual(t, originalAPIKey, newAPIKey)
	settingsAfterAPIKeyRotation, err := q.GetPublicAccessSettings(ctx, sqlc.GetPublicAccessSettingsParams{
		ID: monitor.ID, UserID: owner.ID,
	})
	require.NoError(t, err)
	assert.True(t, settingsAfterAPIKeyRotation, "heartbeat-key rotation must preserve public access")

	disabled, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{
		ID: monitor.ID, UserID: owner.ID, IsPublic: false,
	})
	require.NoError(t, err)
	assert.False(t, disabled)
	_, err = q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{ID: monitor.ID})
	assert.ErrorIs(t, err, pgx.ErrNoRows)

	reenabled, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{
		ID: monitor.ID, UserID: owner.ID, IsPublic: true,
	})
	require.NoError(t, err)
	assert.True(t, reenabled, "re-enabling restores the same primary-key URL")
	reenabledPage, err := q.GetMonitorPage(ctx, sqlc.GetMonitorPageParams{ID: monitor.ID})
	require.NoError(t, err)
	assert.Equal(t, monitor.ID, reenabledPage.ID)

	_, err = q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{
		ID: monitor.ID, UserID: otherUser.ID, IsPublic: false,
	})
	assert.ErrorIs(t, err, pgx.ErrNoRows, "non-owner must not mutate public access")
}

// ---------------------------------------------------------------------------
// Service-reported message/status (migration 000014)
// ---------------------------------------------------------------------------

// TestInsertMonitorEvent_ServiceFields round-trips the service columns through
// Postgres, including the partial cases where only one field was reported.
func TestInsertMonitorEvent_ServiceFields(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-event@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-event-monitor")

	tests := []struct {
		name    string
		message pgtype.Text
		status  pgtype.Text
	}{
		{
			name:    "both fields",
			message: pgtype.Text{String: "db pool exhausted", Valid: true},
			status:  pgtype.Text{String: "error", Valid: true},
		},
		{
			name:    "message only",
			message: pgtype.Text{String: "disk almost full", Valid: true},
		},
		{
			name:   "status only",
			status: pgtype.Text{String: "warning", Valid: true},
		},
		{
			name:    "unicode is preserved byte for byte",
			message: pgtype.Text{String: "café 😀 队列已满", Valid: true},
			status:  pgtype.Text{String: "错误", Valid: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
				MonitorID:      m.ID,
				EventType:      sqlc.MonitorEventCustom,
				ServiceMessage: tt.message,
				ServiceStatus:  tt.status,
			}))

			rows, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
				MonitorID:    m.ID,
				ViewerUserID: viewerID(user.ID),
				LimitCount:   1,
			})
			require.NoError(t, err)
			require.Len(t, rows, 1)

			assert.Equal(t, sqlc.MonitorEventCustom, rows[0].EventType)
			assert.Equal(t, tt.message.Valid, rows[0].ServiceMessage.Valid)
			assert.Equal(t, tt.message.String, rows[0].ServiceMessage.String)
			assert.Equal(t, tt.status.Valid, rows[0].ServiceStatus.Valid)
			assert.Equal(t, tt.status.String, rows[0].ServiceStatus.String)
		})
	}
}

// TestInsertMonitorEvent_TransitionEventsHaveNullServiceFields protects the
// pre-existing event types from regressing to empty strings.
func TestInsertMonitorEvent_TransitionEventsHaveNullServiceFields(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-null@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-null-monitor")

	require.NoError(t, q.InsertMonitorEvent(ctx, sqlc.InsertMonitorEventParams{
		MonitorID: m.ID,
		EventType: sqlc.MonitorEventFirstPing,
	}))

	rows, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
		MonitorID:    m.ID,
		ViewerUserID: viewerID(user.ID),
		LimitCount:   10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.False(t, rows[0].ServiceMessage.Valid, "transition events store NULL, not ''")
	assert.False(t, rows[0].ServiceStatus.Valid)
}

// TestMonitorEvents_EventTypeCheckConstraint verifies migration 000014 widened
// the CHECK to admit 'custom' without loosening it any further.
func TestMonitorEvents_EventTypeCheckConstraint(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-check@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-check-monitor")

	for _, valid := range []string{"first_ping", "down", "recovery", "custom"} {
		_, err := pool.Exec(ctx,
			"INSERT INTO monitor_events (monitor_id, event_type) VALUES ($1, $2)", m.ID, valid)
		assert.NoError(t, err, "event_type %q should be accepted", valid)
	}

	_, err := pool.Exec(ctx,
		"INSERT INTO monitor_events (monitor_id, event_type) VALUES ($1, $2)", m.ID, "bogus")
	assert.Error(t, err, "unknown event_type must still be rejected")
}

// TestEnqueueAlert_ServiceFields round-trips the service columns on alert_queue.
func TestEnqueueAlert_ServiceFields(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-alert@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-alert-monitor")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID:      m.ID,
		AlertType:      sqlc.AlertTypeCustom,
		ServiceMessage: pgtype.Text{String: "db pool exhausted", Valid: true},
		ServiceStatus:  pgtype.Text{String: "error", Valid: true},
	})
	require.NoError(t, err)

	assert.Equal(t, sqlc.AlertTypeCustom, alert.AlertType)
	assert.Equal(t, "pending", alert.Status)
	assert.True(t, alert.ServiceMessage.Valid)
	assert.Equal(t, "db pool exhausted", alert.ServiceMessage.String)
	assert.True(t, alert.ServiceStatus.Valid)
	assert.Equal(t, "error", alert.ServiceStatus.String)
}

// TestEnqueueAlert_DownHasNullServiceFields protects the existing alert types.
func TestEnqueueAlert_DownHasNullServiceFields(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-alert-null@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-alert-null-monitor")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID: m.ID,
		AlertType: sqlc.AlertTypeDown,
	})
	require.NoError(t, err)
	assert.False(t, alert.ServiceMessage.Valid)
	assert.False(t, alert.ServiceStatus.Valid)
}

// TestAlertQueue_AlertTypeCheckConstraint mirrors the monitor_events check.
func TestAlertQueue_AlertTypeCheckConstraint(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-alert-check@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-alert-check-monitor")

	for _, valid := range []string{"down", "recovery", "custom"} {
		_, err := pool.Exec(ctx,
			"INSERT INTO alert_queue (monitor_id, alert_type) VALUES ($1, $2)", m.ID, valid)
		assert.NoError(t, err, "alert_type %q should be accepted", valid)
	}

	_, err := pool.Exec(ctx,
		"INSERT INTO alert_queue (monitor_id, alert_type) VALUES ($1, $2)", m.ID, "bogus")
	assert.Error(t, err, "unknown alert_type must still be rejected")
}

// TestCompleteAlert_PreservesServiceFields is the archival regression guard:
// the CTE enumerates columns, so a missed column silently drops the reported
// text when the alert moves to alert_history.
func TestCompleteAlert_PreservesServiceFields(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-complete@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-complete-monitor")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID:      m.ID,
		AlertType:      sqlc.AlertTypeCustom,
		ServiceMessage: pgtype.Text{String: "db pool exhausted", Valid: true},
		ServiceStatus:  pgtype.Text{String: "error", Valid: true},
	})
	require.NoError(t, err)
	_, err = q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1})
	require.NoError(t, err)

	n, err := q.CompleteAlert(ctx, sqlc.CompleteAlertParams{ID: alert.ID})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	var message, status string
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT service_message, service_status FROM alert_history WHERE id = $1", alert.ID,
	).Scan(&message, &status))

	assert.Equal(t, "db pool exhausted", message, "message must survive archival")
	assert.Equal(t, "error", status, "status must survive archival")
}

// TestFailAlertFinal_PreservesServiceFields covers the other archival path.
func TestFailAlertFinal_PreservesServiceFields(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()

	user := createTestUser(t, q, "svc-fail@example.com")
	m := createTestMonitor(t, q, user.ID, "svc-fail-monitor")

	alert, err := q.EnqueueAlert(ctx, sqlc.EnqueueAlertParams{
		MonitorID:      m.ID,
		AlertType:      sqlc.AlertTypeCustom,
		ServiceMessage: pgtype.Text{String: "upstream slow", Valid: true},
		ServiceStatus:  pgtype.Text{String: "warning", Valid: true},
	})
	require.NoError(t, err)
	_, err = q.DequeueAlerts(ctx, sqlc.DequeueAlertsParams{BatchSize: 1})
	require.NoError(t, err)

	n, err := q.FailAlertFinal(ctx, sqlc.FailAlertFinalParams{
		ID:          alert.ID,
		ErrorDetail: pgtype.Text{String: "smtp unreachable", Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	var message, status string
	require.NoError(t, pool.QueryRow(ctx,
		"SELECT service_message, service_status FROM alert_history WHERE id = $1", alert.ID,
	).Scan(&message, &status))

	assert.Equal(t, "upstream slow", message)
	assert.Equal(t, "warning", status)
}

// 'custom' rows carry owner-only service text. Non-owner viewers (anonymous or
// signed-in) of a public monitor must never receive them; the owner still does.
func TestListMonitorEvents_CustomRowsAreOwnerOnly(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "custom-owner@example.com")
	other := createTestUser(t, q, "custom-other@example.com")
	m := createTestMonitor(t, q, owner.ID, "custom-visibility")
	_, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{ID: m.ID, UserID: owner.ID, IsPublic: true})
	require.NoError(t, err)

	for _, ev := range []sqlc.InsertMonitorEventParams{
		{MonitorID: m.ID, EventType: sqlc.MonitorEventFirstPing},
		{MonitorID: m.ID, EventType: sqlc.MonitorEventCustom,
			ServiceMessage: pgtype.Text{String: "db pool exhausted", Valid: true}},
		{MonitorID: m.ID, EventType: sqlc.MonitorEventCustom,
			ServiceStatus: pgtype.Text{String: "degraded", Valid: true}},
		{MonitorID: m.ID, EventType: sqlc.MonitorEventDown},
	} {
		require.NoError(t, q.InsertMonitorEvent(ctx, ev))
		time.Sleep(2 * time.Millisecond)
	}

	tests := []struct {
		name       string
		viewer     pgtype.UUID
		wantTypes  []string
		wantCustom int
	}{
		{"owner sees custom rows", viewerID(owner.ID),
			[]string{"down", "custom", "custom", "first_ping"}, 2},
		{"signed-in non-owner gets no custom rows", viewerID(other.ID),
			[]string{"down", "first_ping"}, 0},
		{"anonymous gets no custom rows", pgtype.UUID{},
			[]string{"down", "first_ping"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
				MonitorID: m.ID, ViewerUserID: tt.viewer, LimitCount: 10,
			})
			require.NoError(t, err)
			types := make([]string, len(rows))
			custom := 0
			for i, r := range rows {
				types[i] = r.EventType
				if r.EventType == sqlc.MonitorEventCustom {
					custom++
				} else {
					assert.False(t, r.ServiceMessage.Valid, "transition rows carry no service text")
					assert.False(t, r.ServiceStatus.Valid)
				}
			}
			assert.Equal(t, tt.wantTypes, types)
			assert.Equal(t, tt.wantCustom, custom)
		})
	}
}

// The custom-row filter is applied in SQL, so LIMIT counts only visible rows:
// a non-owner paging 1-at-a-time through interleaved custom rows must still see
// every visible row exactly once and get a full page whenever more exist.
func TestListMonitorEvents_CustomFilterKeepsPaginationFull(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()

	owner := createTestUser(t, q, "custom-page-owner@example.com")
	m := createTestMonitor(t, q, owner.ID, "custom-pagination")
	_, err := q.SetPublicAccess(ctx, sqlc.SetPublicAccessParams{ID: m.ID, UserID: owner.ID, IsPublic: true})
	require.NoError(t, err)

	// Oldest → newest: first_ping, custom, custom, recovery, custom, down.
	for _, et := range []string{"first_ping", "custom", "custom", "recovery", "custom", "down"} {
		params := sqlc.InsertMonitorEventParams{MonitorID: m.ID, EventType: et}
		if et == sqlc.MonitorEventCustom {
			params.ServiceMessage = pgtype.Text{String: "hidden", Valid: true}
		}
		require.NoError(t, q.InsertMonitorEvent(ctx, params))
		time.Sleep(2 * time.Millisecond)
	}

	var seen []string
	var before pgtype.Timestamptz
	var beforeID pgtype.UUID
	for i := 0; i < 5; i++ {
		page, err := q.ListMonitorEvents(ctx, sqlc.ListMonitorEventsParams{
			MonitorID: m.ID, LimitCount: 2, Before: before, BeforeID: beforeID,
		})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			seen = append(seen, r.EventType)
		}
		if i == 0 {
			assert.Len(t, page, 2, "first page is full despite custom rows interleaved")
		}
		last := page[len(page)-1]
		before = pgtype.Timestamptz{Time: last.OccurredAt, Valid: true}
		beforeID = pgtype.UUID{Bytes: last.ID, Valid: true}
	}
	assert.Equal(t, []string{"down", "recovery", "first_ping"}, seen)
}
