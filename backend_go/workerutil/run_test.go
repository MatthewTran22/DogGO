package workerutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db"
	"watchemgo/db/sqlc"
)

const subprocessEnv = "WORKERUTIL_RUN_SUBPROCESS"

// TestRunSubprocess is not a real test: it is re-executed by the fatal-path
// tests below in a child process, where Run's log.Fatal can exit safely.
func TestRunSubprocess(t *testing.T) {
	if os.Getenv(subprocessEnv) != "1" {
		t.Skip("helper process only")
	}
	Run(Config{
		Name:                "subprocess-worker",
		DefaultPollInterval: time.Second,
		DefaultMetricsPort:  "0",
		Setup: func(*sqlc.Queries) OnTickFunc {
			return func(context.Context) {}
		},
	})
	t.Fatal("Run returned in subprocess; expected log.Fatal")
}

// runFatal executes Run in a child process with the given env overrides and
// returns its combined output, asserting it exited with status 1.
func runFatal(t *testing.T, env map[string]string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunSubprocess$", "-test.count=1")
	cmd.Env = append(os.Environ(), subprocessEnv+"=1")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	require.True(t, errors.As(err, &exitErr), "expected non-zero exit, got err=%v output=%s", err, out)
	assert.Equal(t, 1, exitErr.ExitCode(), "output: %s", out)
	return string(out)
}

func TestRun_MissingDatabaseURL(t *testing.T) {
	out := runFatal(t, map[string]string{"DATABASE_URL": ""})
	assert.Contains(t, out, "DATABASE_URL is required")
}

func TestRun_InvalidPollInterval(t *testing.T) {
	out := runFatal(t, map[string]string{
		"DATABASE_URL":  "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
		"POLL_INTERVAL": "ten-seconds",
	})
	assert.Contains(t, out, "Invalid POLL_INTERVAL")
}

func TestRun_BareNumberPollIntervalRejected(t *testing.T) {
	out := runFatal(t, map[string]string{
		"DATABASE_URL":  "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
		"POLL_INTERVAL": "10",
	})
	assert.Contains(t, out, "Invalid POLL_INTERVAL")
}

// An unreachable database used to make the worker exit, so Docker restarted
// it in a loop until PostgreSQL came up. Now it stays up and waits.
func TestRun_WaitsForAnUnreachableDatabase(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunSubprocess$", "-test.count=1")
	cmd.Env = append(os.Environ(), subprocessEnv+"=1",
		"DATABASE_URL=postgres://u:p@127.0.0.1:1/db?sslmode=disable&connect_timeout=1",
		"POLL_INTERVAL=10ms")
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	// exited is closed when the child exits; waitErr holds why.
	exited := make(chan struct{})
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })

	deadline := time.After(10 * time.Second)
	for !strings.Contains(out.String(), "waiting for database") {
		select {
		case <-exited:
			t.Fatalf("worker exited instead of waiting (err=%v): %s", waitErr, out.String())
		case <-deadline:
			t.Fatalf("worker never reported waiting: %s", out.String())
		case <-time.After(50 * time.Millisecond):
		}
	}
	select {
	case <-exited:
		t.Fatalf("worker exited while the database was still down (err=%v): %s", waitErr, out.String())
	case <-time.After(1500 * time.Millisecond):
		// Still waiting, as intended.
	}
}

// syncBuffer is a bytes.Buffer safe for the child's writer and the test's reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRun_UnparsableDatabaseURL(t *testing.T) {
	out := runFatal(t, map[string]string{
		"DATABASE_URL": "postgres://u:p@localhost:5432/db?sslmode=bogus",
	})
	assert.Contains(t, out, "parse database URL")
	assert.Contains(t, out, "parse database URL")
}

// freePort reserves and releases a loopback TCP port for the metrics server.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	return strconv.Itoa(port)
}

// TestRun_TicksAndShutsDownOnSignal runs the full worker lifecycle in-process
// against the configured test database: Setup receives queries, onTick runs on
// the POLL_INTERVAL ticker, the metrics server serves, and SIGTERM makes Run
// cancel the tick context, stop the metrics server and return.
func TestRun_TicksAndShutsDownOnSignal(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping: DATABASE_URL not set")
	}
	pool, err := db.Connect(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	pool.Close()
	require.NoError(t, db.RunMigrations(dbURL))

	port := freePort(t)
	t.Setenv("POLL_INTERVAL", "10ms")
	t.Setenv("METRICS_PORT", port)

	var setupCalls atomic.Int32
	var ticks atomic.Int32
	tickCtxs := make(chan context.Context, 100)
	thirdTick := make(chan struct{})

	cfg := Config{
		Name:                "test-worker",
		DefaultPollInterval: time.Hour, // must be overridden by POLL_INTERVAL
		DefaultMetricsPort:  "1",       // must be overridden by METRICS_PORT
		Setup: func(q *sqlc.Queries) OnTickFunc {
			setupCalls.Add(1)
			assert.NotNil(t, q)
			return func(ctx context.Context) {
				n := ticks.Add(1)
				select {
				case tickCtxs <- ctx:
				default:
				}
				if n == 3 {
					close(thirdTick)
				}
			}
		},
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(cfg)
	}()

	select {
	case <-thirdTick:
	case <-done:
		t.Fatal("Run returned before ticking")
	case <-time.After(30 * time.Second):
		t.Fatal("onTick was not called three times (POLL_INTERVAL override not applied?)")
	}

	// Ticks only start after signal handling is installed, so it is now safe
	// to signal ourselves. The metrics server must be up on METRICS_PORT.
	metricsURL := fmt.Sprintf("http://127.0.0.1:%s/metrics", port)
	resp, err := http.Get(metricsURL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	tickCtx := <-tickCtxs
	require.NoError(t, tickCtx.Err(), "tick context cancelled before shutdown")

	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after SIGTERM")
	}

	assert.Equal(t, int32(1), setupCalls.Load(), "Setup must be called exactly once")
	assert.ErrorIs(t, tickCtx.Err(), context.Canceled, "tick context must be cancelled on shutdown")

	// Metrics server is shut down.
	client := &http.Client{Timeout: time.Second}
	if resp, err := client.Get(metricsURL); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("metrics server still serving after shutdown: %d", resp.StatusCode)
	}
}
