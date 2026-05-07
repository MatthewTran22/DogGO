// Package main implements a post-deployment smoke test binary.
// It validates that a deployed DogGO instance is healthy and
// that key endpoints respond with expected status codes and bodies.
//
// Usage:
//
//	SMOKE_BASE_URL=http://watchemgo:8080 SMOKE_METRICS_URL=http://watchemgo:9090 \
//	SMOKE_STALECHECKER_URL=http://stalechecker:9100 SMOKE_ALERTWORKER_URL=http://alertworker:9200 \
//	SMOKE_NGINX_METRICS_URL=http://nginx:9300 ./smoketest
//
// SMOKE_NGINX_URL and SMOKE_NGINX_METRICS_URL are optional. When both are
// empty (e.g., on app-only VMs that do not deploy nginx), the nginx-related
// checks are skipped instead of failing.
package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type smokeTest struct {
	Name               string
	Method             string
	URL                string
	Headers            map[string]string
	ExpectStatus       int
	ExpectBodyContains string
	// NoFollowRedirect prevents the HTTP client from following redirects.
	// Use this when asserting that an endpoint returns a redirect status.
	NoFollowRedirect bool
}

func main() {
	required := []string{
		"SMOKE_BASE_URL",
		"SMOKE_METRICS_URL",
		"SMOKE_STALECHECKER_URL",
		"SMOKE_ALERTWORKER_URL",
	}
	var missing []string
	for _, env := range required {
		if os.Getenv(env) == "" {
			missing = append(missing, env)
		}
	}
	if len(missing) > 0 {
		fmt.Fprintf(os.Stderr, "missing required env vars: %s\n", strings.Join(missing, ", "))
		os.Exit(1)
	}

	baseURL := os.Getenv("SMOKE_BASE_URL")
	metricsURL := os.Getenv("SMOKE_METRICS_URL")
	stalecheckerURL := os.Getenv("SMOKE_STALECHECKER_URL")
	alertworkerURL := os.Getenv("SMOKE_ALERTWORKER_URL")
	// Optional: only set on VMs that deploy nginx (i.e., the rate limiter).
	// When empty, the nginx-related checks below are skipped.
	nginxURL := os.Getenv("SMOKE_NGINX_URL")
	nginxMetricsURL := os.Getenv("SMOKE_NGINX_METRICS_URL")
	// Both must be set together; if only one is set, treat as misconfiguration.
	if (nginxURL == "") != (nginxMetricsURL == "") {
		fmt.Fprintln(os.Stderr, "SMOKE_NGINX_URL and SMOKE_NGINX_METRICS_URL must be set together (or both empty)")
		os.Exit(1)
	}

	tests := []smokeTest{
		// --- Infrastructure ---
		{
			Name:               "readiness",
			Method:             "GET",
			URL:                baseURL + "/health/ready",
			ExpectStatus:       200,
			ExpectBodyContains: `"status":"ok"`,
		},
		// --- Config / env vars ---
		{
			Name:         "config",
			Method:       "GET",
			URL:          baseURL + "/api/config",
			ExpectStatus: 200,
		},
		// --- SPA served by nginx ---
		// nginx bakes the React build into its image and serves it on /.
		// Vite hashes asset filenames so we can't pin a specific JS/CSS
		// path; instead we verify the SPA shell on / and the deep-link
		// fallback (try_files ... /index.html) on a non-root route.
		{
			Name:               "spa-shell",
			Method:             "GET",
			URL:                nginxURL + "/",
			ExpectStatus:       200,
			ExpectBodyContains: `<div id="root"`,
		},
		{
			Name:               "spa-fallback",
			Method:             "GET",
			URL:                nginxURL + "/dashboard",
			ExpectStatus:       200,
			ExpectBodyContains: `<div id="root"`,
		},
		// --- OAuth routing (all 3 providers should redirect) ---
		{
			Name:             "oauth-google",
			Method:           "GET",
			URL:              baseURL + "/auth/google",
			ExpectStatus:     http.StatusTemporaryRedirect,
			NoFollowRedirect: true,
		},
		{
			Name:             "oauth-github",
			Method:           "GET",
			URL:              baseURL + "/auth/github",
			ExpectStatus:     http.StatusTemporaryRedirect,
			NoFollowRedirect: true,
		},
		{
			Name:             "oauth-discord",
			Method:           "GET",
			URL:              baseURL + "/auth/discord",
			ExpectStatus:     http.StatusTemporaryRedirect,
			NoFollowRedirect: true,
		},
		// --- Heartbeat error paths ---
		{
			Name:         "heartbeat-no-auth",
			Method:       "POST",
			URL:          baseURL + "/api/heartbeat",
			ExpectStatus: 401,
		},
		{
			Name:         "heartbeat-bad-key",
			Method:       "POST",
			URL:          baseURL + "/api/heartbeat",
			Headers:      map[string]string{"Authorization": "Bearer 00000000-0000-0000-0000-000000000000"},
			ExpectStatus: 404,
		},
		// --- Auth middleware rejects unauthenticated requests ---
		{
			Name:         "servers-unauthed",
			Method:       "GET",
			URL:          baseURL + "/api/servers",
			ExpectStatus: 401,
		},
		// --- Prometheus metrics ---
		{
			Name:               "metrics-web",
			Method:             "GET",
			URL:                metricsURL + "/metrics",
			ExpectStatus:       200,
			ExpectBodyContains: "go_goroutines",
		},
		{
			Name:               "metrics-stalechecker",
			Method:             "GET",
			URL:                stalecheckerURL + "/metrics",
			ExpectStatus:       200,
			ExpectBodyContains: "go_goroutines",
		},
		{
			Name:               "metrics-alertworker",
			Method:             "GET",
			URL:                alertworkerURL + "/metrics",
			ExpectStatus:       200,
			ExpectBodyContains: "go_goroutines",
		},
	}

	// Heartbeat through nginx exercises the Lua rate limiter so the
	// watchemgo_ratelimit_checks_total counter is non-zero before the
	// metrics scrape — lua-resty-prometheus omits never-touched counters.
	// Skipped on app-only VMs (no nginx deployed).
	if nginxURL != "" {
		tests = append(tests,
			smokeTest{
				Name:         "heartbeat-through-nginx",
				Method:       "POST",
				URL:          nginxURL + "/api/heartbeat",
				Headers:      map[string]string{"Authorization": "Bearer 00000000-0000-0000-0000-000000000000"},
				ExpectStatus: 404,
			},
			smokeTest{
				Name:               "metrics-nginx-ratelimit",
				Method:             "GET",
				URL:                nginxMetricsURL + "/metrics",
				ExpectStatus:       200,
				ExpectBodyContains: "watchemgo_ratelimit_checks_total",
			},
		)
	}

	fmt.Println("=== DogGO Smoke Tests ===")
	fmt.Printf("Base URL:         %s\n", baseURL)
	fmt.Printf("Metrics URL:      %s\n", metricsURL)
	fmt.Printf("Stalechecker URL: %s\n", stalecheckerURL)
	fmt.Printf("Alertworker URL:  %s\n", alertworkerURL)
	if nginxURL != "" {
		fmt.Printf("Nginx URL:        %s\n", nginxURL)
		fmt.Printf("Nginx Metrics URL: %s\n", nginxMetricsURL)
	} else {
		fmt.Println("Nginx checks:     skipped (SMOKE_NGINX_URL not set)")
	}
	fmt.Println()

	// Wait for readiness before running the full suite.
	if err := waitForReady(baseURL+"/health/ready", 60*time.Second); err != nil {
		fmt.Fprintf(os.Stderr, "FAIL  readiness probe never passed: %v\n", err)
		os.Exit(1)
	}

	failed := 0
	for _, t := range tests {
		if err := runTest(t); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL  %-25s %v\n", t.Name, err)
			failed++
		} else {
			fmt.Printf("PASS  %-25s %d %s\n", t.Name, t.ExpectStatus, t.URL)
		}
	}

	fmt.Println()
	if failed > 0 {
		fmt.Fprintf(os.Stderr, "%d/%d smoke tests FAILED\n", failed, len(tests))
		os.Exit(1)
	}
	fmt.Printf("All %d smoke tests passed\n", len(tests))
}

// waitForReady polls the readiness endpoint until it returns 200 or the
// timeout expires. This accounts for app startup time (migrations, timer
// hydration, etc.).
func waitForReady(url string, timeout time.Duration) error {
	client := &http.Client{Timeout: 5 * time.Second}
	deadline := time.Now().Add(timeout)

	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
			time.Sleep(2 * time.Second)
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			return nil
		}
		lastErr = fmt.Errorf("status %d", resp.StatusCode)
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("timed out after %s: %v", timeout, lastErr)
}

func runTest(t smokeTest) error {
	client := &http.Client{
		Timeout: 10 * time.Second,
		// nginx presents a cert for doggo.ink, but smoke tests reach it
		// via the internal `nginx` container hostname (CN mismatch).
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	if t.NoFollowRedirect {
		client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}

	req, err := http.NewRequest(t.Method, t.URL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	for k, v := range t.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != t.ExpectStatus {
		return fmt.Errorf("expected status %d, got %d", t.ExpectStatus, resp.StatusCode)
	}

	if t.ExpectBodyContains != "" {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20)) // 1 MB max
		if err != nil {
			return fmt.Errorf("read body: %w", err)
		}
		if !strings.Contains(string(body), t.ExpectBodyContains) {
			return fmt.Errorf("body missing %q", t.ExpectBodyContains)
		}
	}

	return nil
}
