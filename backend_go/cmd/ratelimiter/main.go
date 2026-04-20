// Package main implements a standalone rate-limiting reverse proxy for the
// heartbeat endpoint. It checks a Postgres-backed sliding window table
// (rate_limits) and either forwards the request to the upstream watchemgo
// server or returns 429 Too Many Requests.
//
// Usage:
//
//	DATABASE_URL=postgres://... UPSTREAM_URL=http://watchemgo:8080 ./ratelimiter
package main

import (
	"context"
	"crypto/sha256"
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

	"github.com/jackc/pgx/v5/pgconn"

	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/metrics"
)

const (
	defaultPort         = "8081"
	defaultUpstream     = "http://watchemgo:8080"
	defaultRateLimit    = 10
	defaultMetricsPort  = "9300"
	cleanupInterval     = 1 * time.Minute
)

func main() {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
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

	pool, err := db.Connect(context.Background(), databaseURL)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}

	if err := db.WaitForReady(context.Background(), pool, 60*time.Second); err != nil {
		pool.Close()
		log.Fatalf("Database schema not ready: %v", err)
	}
	defer pool.Close()

	queries := sqlc.New(pool)

	proxy := httputil.NewSingleHostReverseProxy(upstream)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/heartbeat", heartbeatHandler(queries, proxy, int32(rateLimit)))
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

	// Background cleanup goroutine for expired rate limit windows.
	cleanupCtx, cleanupCancel := context.WithCancel(context.Background())
	defer cleanupCancel()
	go runCleanup(cleanupCtx, queries)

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

	cleanupCancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)

	metricsShutdownCtx, metricsShutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer metricsShutdownCancel()
	_ = metricsSrv.Shutdown(metricsShutdownCtx)

	log.Println("ratelimiter: shutdown complete")
}

// rateLimitChecker is the interface used by heartbeatHandler to check rate
// limits. *sqlc.Queries satisfies this interface.
type rateLimitChecker interface {
	CheckAndIncrementRateLimit(ctx context.Context, keyHash []byte) (int32, error)
}

// heartbeatHandler returns an HTTP handler that rate-limits heartbeat requests
// using a Postgres-backed sliding window, then forwards allowed requests to
// the upstream reverse proxy.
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
			log.Printf("ratelimiter: db error: %v", err)
			// On DB error, fail open — forward the request rather than blocking
			// legitimate heartbeats. The upstream has its own validation.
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

// rateLimitCleaner is the interface used by runCleanup. *sqlc.Queries satisfies it.
type rateLimitCleaner interface {
	CleanupOldRateLimits(ctx context.Context) (pgconn.CommandTag, error)
}

// runCleanup periodically deletes expired rate limit windows from the database.
func runCleanup(ctx context.Context, queries rateLimitCleaner) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := queries.CleanupOldRateLimits(ctx); err != nil {
				log.Printf("ratelimiter: cleanup error: %v", err)
			}
		}
	}
}
