package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func redisURL() string {
	if u := os.Getenv("REDIS_URL"); u != "" {
		return u
	}
	return "redis://localhost:6379/0"
}

// systemTestSetup connects to Redis, returns a *redisRateLimiter,
// and registers a cleanup that flushes the test database.
// Skips the test if Redis is not available.
func systemTestSetup(t *testing.T) *redisRateLimiter {
	t.Helper()

	opts, err := redis.ParseURL(redisURL())
	if err != nil {
		t.Skipf("skipping: invalid REDIS_URL: %v", err)
	}

	client := redis.NewClient(opts)
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Skipf("skipping: cannot connect to Redis: %v", err)
	}

	t.Cleanup(func() {
		client.FlushDB(ctx)
		_ = client.Close()
	})

	return &redisRateLimiter{client: client, window: 60 * time.Second}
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
// Unit tests — mock rate limit checker (no Redis needed)
// ---------------------------------------------------------------------------

type mockRateLimitChecker struct {
	fn func(ctx context.Context, keyHash []byte) (int32, error)
}

func (m *mockRateLimitChecker) CheckAndIncrementRateLimit(ctx context.Context, keyHash []byte) (int32, error) {
	return m.fn(ctx, keyHash)
}

func TestHeartbeatHandler_FailOpen_ForwardsOnRedisError(t *testing.T) {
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

	assert.Equal(t, http.StatusOK, w.Code, "should forward to upstream on Redis error")
	assert.Contains(t, w.Body.String(), "monitor_id")
	assert.Equal(t, int32(1), calls.Load(), "upstream should be called exactly once")
}

// ---------------------------------------------------------------------------
// System tests — require a running Redis (skipped otherwise)
// ---------------------------------------------------------------------------

func TestSystem_FullChain_ForwardsToUpstream(t *testing.T) {
	rl := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusNotFound, `monitor not found`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	handler := heartbeatHandler(rl, proxy, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer 00000000-0000-0000-0000-000000000000")
	handler(w, r)

	assert.Equal(t, http.StatusNotFound, w.Code, "should forward upstream response")
	assert.Contains(t, w.Body.String(), "monitor not found")
	assert.Equal(t, int32(1), calls.Load(), "upstream should be called exactly once")
}

func TestSystem_FullChain_RateLimitExceeded(t *testing.T) {
	rl := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `{"status":"active","monitor_id":"test"}`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	limit := int32(5)
	handler := heartbeatHandler(rl, proxy, limit)

	token := "Bearer rate-limit-test-key-12345"

	for i := int32(1); i <= limit; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
		r.Header.Set("Authorization", token)
		handler(w, r)
		assert.Equal(t, http.StatusOK, w.Code, "request %d should be forwarded", i)
	}
	assert.Equal(t, limit, calls.Load(), "all %d requests should reach upstream", limit)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", token)
	handler(w, r)

	assert.Equal(t, http.StatusTooManyRequests, w.Code, "should return 429")
	assert.Contains(t, w.Body.String(), "rate limit exceeded")
	assert.Equal(t, limit, calls.Load(), "upstream should NOT be called for rate-limited request")
}

func TestSystem_FullChain_IndependentKeys(t *testing.T) {
	rl := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `{"status":"active"}`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	limit := int32(3)
	handler := heartbeatHandler(rl, proxy, limit)

	for i := int32(1); i <= limit+1; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
		r.Header.Set("Authorization", "Bearer key-aaa")
		handler(w, r)
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	r.Header.Set("Authorization", "Bearer key-bbb")
	handler(w, r)

	assert.Equal(t, http.StatusOK, w.Code, "key B should not be rate-limited")
	assert.Equal(t, limit+1, calls.Load())
}

func TestSystem_FullChain_NoAuth_NeverHitsUpstream(t *testing.T) {
	rl := systemTestSetup(t)

	upstream, calls := mockUpstream(t, http.StatusOK, `should not reach here`)
	upstreamURL, _ := url.Parse(upstream.URL)
	proxy := httputil.NewSingleHostReverseProxy(upstreamURL)

	handler := heartbeatHandler(rl, proxy, 10)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	handler(w, r)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Equal(t, int32(0), calls.Load(), "upstream should never be called without auth")
}

// ---------------------------------------------------------------------------
// Redis rate limiter unit test
// ---------------------------------------------------------------------------

func TestRedisRateLimiter_CheckAndIncrement(t *testing.T) {
	rl := systemTestSetup(t)

	ctx := context.Background()
	keyHash := []byte("test-key-hash-for-unit-test-0000")

	count, err := rl.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)
	assert.Equal(t, int32(1), count)

	count, err = rl.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)
	assert.Equal(t, int32(2), count)
}

func TestRedisRateLimiter_TTLIsSet(t *testing.T) {
	opts, err := redis.ParseURL(redisURL())
	if err != nil {
		t.Skipf("skipping: invalid REDIS_URL: %v", err)
	}
	client := redis.NewClient(opts)
	ctx := context.Background()
	if err := client.Ping(ctx).Err(); err != nil {
		t.Skipf("skipping: cannot connect to Redis: %v", err)
	}
	t.Cleanup(func() {
		client.FlushDB(ctx)
		_ = client.Close()
	})

	window := 10 * time.Second
	rl := &redisRateLimiter{client: client, window: window}
	keyHash := []byte("test-ttl-key-hash-0000000000000")

	_, err = rl.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)

	key := "rl:" + hex.EncodeToString(keyHash)
	ttl := client.TTL(ctx, key).Val()
	assert.Greater(t, ttl, time.Duration(0), "key should have a positive TTL")
	assert.LessOrEqual(t, ttl, window, "TTL should not exceed the window duration")
}

func TestRedisRateLimiter_ConcurrentIncrements(t *testing.T) {
	rl := systemTestSetup(t)

	ctx := context.Background()
	keyHash := []byte("test-concurrent-key-hash-000000")

	const goroutines = 50
	var wg sync.WaitGroup
	counts := make([]int32, goroutines)

	wg.Add(goroutines)
	for i := range goroutines {
		go func(idx int) {
			defer wg.Done()
			count, err := rl.CheckAndIncrementRateLimit(ctx, keyHash)
			require.NoError(t, err)
			counts[idx] = count
		}(i)
	}
	wg.Wait()

	// Every goroutine should get a unique count from 1..goroutines.
	seen := make(map[int32]bool, goroutines)
	for _, c := range counts {
		assert.False(t, seen[c], "duplicate count %d — atomic increment violated", c)
		seen[c] = true
	}
	assert.Equal(t, goroutines, len(seen), "expected %d unique counts", goroutines)

	// Final count in Redis should equal total goroutines.
	final, err := rl.CheckAndIncrementRateLimit(ctx, keyHash)
	require.NoError(t, err)
	assert.Equal(t, int32(goroutines+1), final)
}
