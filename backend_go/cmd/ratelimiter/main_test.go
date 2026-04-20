package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/joho/godotenv"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db"
	"watchemgo/db/sqlc"
)

func init() {
	// go test sets cwd to the package dir (cmd/ratelimiter/), so .env is two levels up.
	_ = godotenv.Load("../../.env")
}

func databaseURL() string {
	if u := os.Getenv("DATABASE_URL"); u != "" {
		return u
	}
	return fmt.Sprintf("postgres://watchemgo:%s@localhost:5432/watchemgo?sslmode=disable", os.Getenv("POSTGRES_PASSWORD"))
}

// systemTestSetup connects to Postgres, runs migrations, returns *sqlc.Queries,
// and registers a cleanup that truncates rate_limits after the test.
// Skips the test if Postgres is not available.
func systemTestSetup(t *testing.T) *sqlc.Queries {
	t.Helper()

	ctx := context.Background()
	dbURL := databaseURL()

	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		t.Skipf("skipping: cannot connect to Postgres: %v", err)
	}

	require.NoError(t, db.RunMigrations(dbURL))

	t.Cleanup(func() {
		_, err := pool.Exec(ctx, "TRUNCATE rate_limits")
		if err != nil {
			t.Logf("cleanup truncate failed: %v", err)
		}
		pool.Close()
	})

	return sqlc.New(pool)
}

// mockUpstream creates an httptest.Server that records call count and returns
// the given status code + body. Returns the server and the call counter.
func mockUpstream(t *testing.T, status int, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestParseBearer_Valid(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer abc-123")

	token, ok := parseBearer(r)
	assert.True(t, ok)
	assert.Equal(t, "abc-123", token)
}

func TestParseBearer_Missing(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)

	_, ok := parseBearer(r)
	assert.False(t, ok)
}

func TestParseBearer_WrongScheme(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Basic dXNlcjpwYXNz")

	_, ok := parseBearer(r)
	assert.False(t, ok)
}

func TestParseBearer_EmptyToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer ")

	_, ok := parseBearer(r)
	assert.False(t, ok)
}

func TestParseBearer_WhitespaceToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer   ")

	_, ok := parseBearer(r)
	assert.False(t, ok)
}

func TestHeartbeatHandler_NoAuth(t *testing.T) {
	// No proxy or queries needed — handler should reject before touching them.
	handler := heartbeatHandler(nil, nil, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	handler(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "missing or invalid Authorization header")
}

func TestHeartbeatHandler_BadScheme(t *testing.T) {
	handler := heartbeatHandler(nil, nil, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Basic abc")
	handler(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// ---------------------------------------------------------------------------
// Unit tests — mock rate limit checker (no Postgres needed)
// ---------------------------------------------------------------------------

// mockRateLimitChecker implements rateLimitChecker for unit tests.
type mockRateLimitChecker struct {
	fn func(ctx context.Context, keyHash []byte) (int32, error)
}

func (m *mockRateLimitChecker) CheckAndIncrementRateLimit(ctx context.Context, keyHash []byte) (int32, error) {
	return m.fn(ctx, keyHash)
}

func TestHeartbeatHandler_FailOpen_ForwardsOnDBError(t *testing.T) {
	upstream, calls := mockUpstream(t, http.StatusOK, `{"status":"active","monitor_id":"test"}`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	mock := &mockRateLimitChecker{
		fn: func(_ context.Context, _ []byte) (int32, error) {
			return 0, fmt.Errorf("connection refused")
		},
	}

	handler := heartbeatHandler(mock, proxy, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer some-api-key")
	handler(w, r)

	assert.Equal(t, http.StatusOK, w.Code, "should forward to upstream on DB error")
	assert.Contains(t, w.Body.String(), "monitor_id")
	assert.Equal(t, int32(1), calls.Load(), "upstream should be called exactly once")
}

func TestRunCleanup_StopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		// runCleanup uses cleanupInterval (1 min) ticker, but we cancel
		// immediately so it should exit via ctx.Done() without ticking.
		runCleanup(ctx, &mockRateLimitCleaner{})
	}()

	cancel()

	select {
	case <-done:
		// Goroutine exited after cancellation — success.
	case <-time.After(2 * time.Second):
		t.Fatal("runCleanup goroutine did not exit after context cancellation")
	}
}

// mockRateLimitCleaner implements rateLimitCleaner for unit tests.
type mockRateLimitCleaner struct{}

func (m *mockRateLimitCleaner) CleanupOldRateLimits(_ context.Context) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("DELETE 0"), nil
}

// ---------------------------------------------------------------------------
// System tests — require a running Postgres (skipped otherwise)
// ---------------------------------------------------------------------------

func TestSystem_FullChain_ForwardsToUpstream(t *testing.T) {
	queries := systemTestSetup(t)

	// Mock upstream returns 404 (simulating watchemgo with unknown API key).
	upstream, calls := mockUpstream(t, http.StatusNotFound, `monitor not found`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	handler := heartbeatHandler(queries, proxy, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer 00000000-0000-0000-0000-000000000000")
	handler(w, r)

	// Rate limit check should pass (first request), then forward to upstream.
	assert.Equal(t, http.StatusNotFound, w.Code, "should forward upstream response")
	assert.Contains(t, w.Body.String(), "monitor not found")
	assert.Equal(t, int32(1), calls.Load(), "upstream should be called exactly once")
}

func TestSystem_FullChain_RateLimitExceeded(t *testing.T) {
	queries := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `{"status":"active","monitor_id":"test"}`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	limit := int32(5)
	handler := heartbeatHandler(queries, proxy, limit)

	token := "Bearer rate-limit-test-key-12345"

	// Send requests up to the limit — all should be forwarded.
	for i := int32(1); i <= limit; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
		r.Header.Set("Authorization", token)
		handler(w, r)
		assert.Equal(t, http.StatusOK, w.Code, "request %d should be forwarded", i)
	}
	assert.Equal(t, limit, calls.Load(), "all %d requests should reach upstream", limit)

	// Next request should be rate-limited — NOT forwarded.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", token)
	handler(w, r)

	assert.Equal(t, http.StatusTooManyRequests, w.Code, "should return 429")
	assert.Contains(t, w.Body.String(), "rate limit exceeded")
	assert.Equal(t, limit, calls.Load(), "upstream should NOT be called for rate-limited request")
}

func TestSystem_FullChain_IndependentKeys(t *testing.T) {
	queries := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `{"status":"active"}`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	limit := int32(3)
	handler := heartbeatHandler(queries, proxy, limit)

	// Exhaust limit for key A.
	for i := int32(1); i <= limit+1; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
		r.Header.Set("Authorization", "Bearer key-aaa")
		handler(w, r)
	}

	// Key B should still work — independent counter.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer key-bbb")
	handler(w, r)

	assert.Equal(t, http.StatusOK, w.Code, "key B should not be rate-limited")
	// limit requests for key A forwarded + 1 for key B = limit + 1 total upstream calls.
	assert.Equal(t, limit+1, calls.Load())
}

func TestSystem_FullChain_NoAuth_NeverHitsUpstream(t *testing.T) {
	queries := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `should not reach here`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	handler := heartbeatHandler(queries, proxy, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	// No Authorization header.
	handler(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, int32(0), calls.Load(), "upstream should never be called without auth")
}
