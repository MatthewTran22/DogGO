// Package main implements a standalone rate-limiting reverse proxy for the
// heartbeat endpoint. It checks a Redis-backed counter with automatic TTL
// expiration and either forwards the request to the upstream watchemgo
// server or returns 429 Too Many Requests.
//
// Usage:
//
//	REDIS_URL=redis://localhost:6379/0 UPSTREAM_URL=http://watchemgo:8080 ./ratelimiter
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"watchemgo/metrics"
)

const (
	defaultPort        = "8081"
	defaultUpstream    = "http://watchemgo:8080"
	defaultRedisURL    = "redis://localhost:6379/0"
	defaultRateLimit   = 10
	defaultMetricsPort = "9300"
	rateLimitWindow    = 60 * time.Second
)

// incrWithExpire atomically increments the key and sets a TTL on the first
// increment. This avoids the race where a crash between INCR and EXPIRE
// would leave a key without an expiration.
var incrWithExpire = redis.NewScript(`
local count = redis.call("INCR", KEYS[1])
if count == 1 then
    redis.call("EXPIRE", KEYS[1], ARGV[1])
end
return count
`)

func main() {
	redisURL := os.Getenv("REDIS_URL")
	if redisURL == "" {
		redisURL = defaultRedisURL
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = defaultPort
	}

	upstreamStr := os.Getenv("UPSTREAM_URL")
	if upstreamStr == "" {
		upstreamStr = defaultUpstream
	}

	rateLimit := defaultRateLimit
	if v := os.Getenv("RATE_LIMIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			log.Fatalf("Invalid RATE_LIMIT: %q", v)
		}
		rateLimit = n
	}

	upstream, err := url.Parse(upstreamStr)
	if err != nil {
		log.Fatalf("Invalid UPSTREAM_URL: %v", err)
	}

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		log.Fatalf("Invalid REDIS_URL: %v", err)
	}
	rdb := redis.NewClient(opts)

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	pingErr := rdb.Ping(pingCtx).Err()
	pingCancel()
	if pingErr != nil {
		_ = rdb.Close()
		log.Fatalf("Failed to connect to Redis: %v", pingErr)
	}
	defer func() { _ = rdb.Close() }()

	rl := &redisRateLimiter{client: rdb, window: rateLimitWindow}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.Transport = &http.Transport{
		MaxIdleConnsPerHost: 100,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/heartbeat", heartbeatHandler(rl, proxy, int32(rateLimit)))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"status":"ok"}`)
	})

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	metricsSrv := metrics.ServeMetrics("ratelimiter", defaultMetricsPort, ":")

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)

	go func() {
		log.Printf("ratelimiter: listening on :%s, upstream %s, limit %d/min", port, upstreamStr, rateLimit)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-sigChan
	log.Println("ratelimiter: shutting down")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)

	metricsShutdownCtx, metricsShutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer metricsShutdownCancel()
	_ = metricsSrv.Shutdown(metricsShutdownCtx)

	log.Println("ratelimiter: shutdown complete")
}

// rateLimitChecker is the interface used by heartbeatHandler to check rate
// limits. *redisRateLimiter satisfies this interface.
type rateLimitChecker interface {
	CheckAndIncrementRateLimit(ctx context.Context, keyHash []byte) (int32, error)
}

// redisRateLimiter implements rateLimitChecker using Redis INCR + EXPIRE.
type redisRateLimiter struct {
	client *redis.Client
	window time.Duration
}

// CheckAndIncrementRateLimit atomically increments the counter for the given
// key hash and returns the new count. On the first increment within a window,
// a TTL is set so Redis expires the key automatically.
func (r *redisRateLimiter) CheckAndIncrementRateLimit(ctx context.Context, keyHash []byte) (int32, error) {
	key := "rl:" + hex.EncodeToString(keyHash)
	result, err := incrWithExpire.Run(ctx, r.client, []string{key}, int(r.window.Seconds())).Int64()
	if err != nil {
		return 0, err
	}
	return int32(result), nil
}

// heartbeatHandler returns an HTTP handler that rate-limits heartbeat requests
// using a Redis-backed counter, then forwards allowed requests to the upstream
// reverse proxy.
func heartbeatHandler(queries rateLimitChecker, proxy *httputil.ReverseProxy, limit int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := parseBearer(r)
		if !ok {
			http.Error(w, "missing or invalid Authorization header", http.StatusUnauthorized)
			return
		}

		keyHash := sha256.Sum256([]byte(token))

		metrics.RateLimitChecksTotal.Inc()

		count, err := queries.CheckAndIncrementRateLimit(r.Context(), keyHash[:])
		if err != nil {
			log.Printf("ratelimiter: redis error: %v", err)
			// On Redis error, fail open — forward the request rather than
			// blocking legitimate heartbeats. The upstream has its own validation.
			metrics.RateLimitForwardedTotal.Inc()
			proxy.ServeHTTP(w, r)
			return
		}

		if count > limit {
			metrics.RateLimitExceededTotal.Inc()
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}

		metrics.RateLimitForwardedTotal.Inc()
		proxy.ServeHTTP(w, r)
	}
}

// parseBearer extracts the token from an "Authorization: Bearer <token>" header.
func parseBearer(r *http.Request) (string, bool) {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return "", false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return "", false
	}
	token := strings.TrimSpace(auth[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}
