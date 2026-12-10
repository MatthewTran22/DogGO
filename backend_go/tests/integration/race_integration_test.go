package integration

// Integration tests for the two check-then-act races fixed alongside them:
// the per-user monitor limit and the last-provider unlink guard.
//
// They drive the real HTTP handlers against a real Postgres. Simultaneous
// requests rarely collide by chance (the window is milliseconds), so a
// separate transaction holds the user's locks while two requests queue up
// behind them, then releases them together, the way a real burst of requests
// would race. On the old code both requests succeed; with the fix the second
// sees the first and is refused.
//
// Run with DATABASE_URL pointing at an isolated test database (see CLAUDE.md).
// They create and delete their own user and never truncate tables.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/features"
	"watchemgo/handlers"
)

// raceEnv is one test's server, database handles and user.
type raceEnv struct {
	t       *testing.T
	url     string // DATABASE_URL for side connections (the lock holder)
	appName string // application_name of the app's connections
	pool    *pgxpool.Pool
	q       *sqlc.Queries
	server  *httptest.Server
	userID  uuid.UUID
}

func newRaceEnv(t *testing.T) *raceEnv {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("set DATABASE_URL to an isolated test database to run race integration tests")
	}
	require.NoError(t, db.RunMigrations(dbURL))

	// Tag the app's connections so the test can tell when exactly its own
	// requests are waiting on a lock, even if other tests run concurrently.
	appName := "race_it_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	sep := "?"
	if strings.Contains(dbURL, "?") {
		sep = "&"
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, dbURL+sep+"application_name="+appName)
	require.NoError(t, err, "configured test database unavailable")
	t.Cleanup(pool.Close)
	q := sqlc.New(pool)

	user, err := q.CreateUser(ctx, sqlc.CreateUserParams{
		Email: fmt.Sprintf("%s@example.test", appName),
		Name:  pgtype.Text{String: "Race integration", Valid: true},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = q.DeleteUser(context.Background(), user.ID) }) // cascades

	// The real handlers, wired with the real pool as main() does. Requests are
	// signed in as the test user by injecting the session user, the same value
	// auth.RequireUser puts in the context.
	servers := &handlers.ServerHandler{
		Queries:  q,
		Tx:       handlers.NewPgTx(pool, func(q *sqlc.Queries) handlers.Querier { return q }),
		Features: features.AlertChannels,
	}
	providers := &handlers.ProviderHandler{
		Queries: q,
		Tx:      handlers.NewPgTx(pool, func(q *sqlc.Queries) handlers.ProviderQuerier { return q }),
	}
	signedIn := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx := auth.ContextWithUser(r.Context(), auth.SessionUser{UserID: user.ID.String()})
			next(w, r.WithContext(ctx))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/servers", signedIn(servers.Create))
	mux.HandleFunc("DELETE /api/user/providers/{provider}", signedIn(providers.Unlink))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return &raceEnv{t: t, url: dbURL, appName: appName, pool: pool, q: q, server: server, userID: user.ID}
}

// holdLocks opens a separate transaction that runs the given locking
// statements and keeps the locks until release is called.
func (e *raceEnv) holdLocks(statements ...string) (release func()) {
	e.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.url)
	require.NoError(e.t, err)
	tx, err := conn.Begin(ctx)
	require.NoError(e.t, err)
	for _, s := range statements {
		_, err := tx.Exec(ctx, s, e.userID)
		require.NoError(e.t, err)
	}
	var once sync.Once
	release = func() {
		once.Do(func() {
			_ = tx.Commit(ctx)
			_ = conn.Close(ctx)
		})
	}
	e.t.Cleanup(release)
	return release
}

// waitForBlockedRequests waits until n of the app's own connections are
// blocked on a lock, i.e. the simultaneous requests are queued up.
func (e *raceEnv) waitForBlockedRequests(n int) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		var blocked int
		err := e.pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE application_name = $1 AND wait_event_type = 'Lock'`, e.appName).Scan(&blocked)
		return err == nil && blocked >= n
	}, 10*time.Second, 10*time.Millisecond, "the requests never queued up behind the held lock")
}

// startAll sends the requests concurrently. The returned function waits for
// them to finish and returns their status codes, in request order.
func (e *raceEnv) startAll(reqs ...*http.Request) (results func() []int) {
	codes := make([]int, len(reqs))
	var wg sync.WaitGroup
	for i, req := range reqs {
		wg.Add(1)
		go func(i int, req *http.Request) {
			defer wg.Done()
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				codes[i] = -1
				return
			}
			_ = resp.Body.Close()
			codes[i] = resp.StatusCode
		}(i, req)
	}
	return func() []int {
		wg.Wait()
		return codes
	}
}

func (e *raceEnv) request(method, path, body string) *http.Request {
	e.t.Helper()
	req, err := http.NewRequest(method, e.server.URL+path, strings.NewReader(body))
	require.NoError(e.t, err)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func (e *raceEnv) count(sql string) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.pool.QueryRow(context.Background(), sql, e.userID).Scan(&n))
	return n
}

func createBody(name string) string {
	b, _ := json.Marshal(map[string]any{"name": name, "interval_sec": 60, "grace_period": 3})
	return string(b)
}

func TestRace_ConcurrentCreatesCannotExceedTheMonitorLimit(t *testing.T) {
	e := newRaceEnv(t)
	_, err := e.pool.Exec(context.Background(), "UPDATE users SET monitor_limit = 1 WHERE id = $1", e.userID)
	require.NoError(t, err)

	release := e.holdLocks("SELECT 1 FROM users WHERE id = $1 FOR UPDATE")
	results := e.startAll(
		e.request(http.MethodPost, "/api/servers", createBody("race-a")),
		e.request(http.MethodPost, "/api/servers", createBody("race-b")),
	)
	e.waitForBlockedRequests(2)
	release()

	assert.ElementsMatch(t, []int{http.StatusCreated, http.StatusForbidden}, results(),
		"one create must succeed and the other hit the limit")
	assert.Equal(t, 1, e.count("SELECT count(*) FROM monitors WHERE user_id = $1"),
		"a limit of 1 must leave exactly 1 monitor")
}

func TestRace_ConcurrentUnlinksCannotRemoveTheLastProvider(t *testing.T) {
	e := newRaceEnv(t)
	ctx := context.Background()
	for _, p := range []string{"google", "github"} {
		require.NoError(t, e.q.LinkProvider(ctx, sqlc.LinkProviderParams{
			UserID: e.userID, Provider: p, ProviderID: e.appName + "-" + p,
		}))
	}

	// Lock the provider rows too, so the old code (which only touched those
	// rows) would also have queued up and raced.
	release := e.holdLocks(
		"SELECT 1 FROM users WHERE id = $1 FOR UPDATE",
		"SELECT 1 FROM user_providers WHERE user_id = $1 FOR UPDATE",
	)
	results := e.startAll(
		e.request(http.MethodDelete, "/api/user/providers/google", ""),
		e.request(http.MethodDelete, "/api/user/providers/github", ""),
	)
	e.waitForBlockedRequests(2)
	release()

	assert.ElementsMatch(t, []int{http.StatusNoContent, http.StatusConflict}, results(),
		"one unlink must succeed and the other be refused as the last provider")
	assert.Equal(t, 1, e.count("SELECT count(*) FROM user_providers WHERE user_id = $1"),
		"the user must keep one provider to sign in with")
}
