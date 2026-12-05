package handlers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// unsentErr is what pgconn reports for a request that never reached the
// server (refused connect, dead idle connection): SafeToRetry() == true.
type unsentErr struct{}

func (unsentErr) Error() string     { return "dial tcp: connect: connection refused" }
func (unsentErr) SafeToRetry() bool { return true }

func pingWith(t *testing.T, record func(ctx context.Context) (sqlc.RecordHeartbeatRow, error)) (*httptest.ResponseRecorder, time.Duration) {
	t.Helper()
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(ctx context.Context, _ uuid.UUID) (sqlc.RecordHeartbeatRow, error) { return record(ctx) },
		getMonitorStatusByAPIKeyFn: func(ctx context.Context, _ uuid.UUID) (string, error) {
			_, err := record(ctx)
			return sqlc.MonitorStatusActive, err
		},
	}}
	w := httptest.NewRecorder()
	start := time.Now()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", uuid.New().String()))
	return w, time.Since(start)
}

func TestPing_DatabaseUnavailableReturns503WithRetryAfter(t *testing.T) {
	cases := map[string]error{
		"refused connection":       unsentErr{},
		"postgres starting up":     &pgconn.PgError{Code: "57P03"},
		"postgres shutting down":   &pgconn.PgError{Code: "57P01"},
		"connection exception":     &pgconn.PgError{Code: "08006"},
		"too many connections":     &pgconn.PgError{Code: "53300"},
		"network error":            &net.OpError{Op: "read", Err: errors.New("connection reset by peer")},
		"wrapped network error":    fmt.Errorf("record heartbeat: %w", &net.OpError{Op: "dial", Err: errors.New("no route to host")}),
		"time limit (pool waited)": context.DeadlineExceeded,
	}
	for name, dbErr := range cases {
		t.Run(name, func(t *testing.T) {
			w, _ := pingWith(t, func(context.Context) (sqlc.RecordHeartbeatRow, error) { return sqlc.RecordHeartbeatRow{}, dbErr })
			assert.Equal(t, http.StatusServiceUnavailable, w.Code)
			assert.Equal(t, "5", w.Header().Get("Retry-After"))
		})
	}
}

func TestPing_QueryBugsStay500(t *testing.T) {
	for name, dbErr := range map[string]error{
		"syntax error":     &pgconn.PgError{Code: "42601"},
		"check violation":  &pgconn.PgError{Code: "23514"},
		"plain error text": errors.New("connection refused"), // text alone isn't a signal
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := pingWith(t, func(context.Context) (sqlc.RecordHeartbeatRow, error) { return sqlc.RecordHeartbeatRow{}, dbErr })
			assert.Equal(t, http.StatusInternalServerError, w.Code)
			assert.Empty(t, w.Header().Get("Retry-After"))
		})
	}
}

func TestPing_HungDatabaseIsCutOffByTheTimeLimit(t *testing.T) {
	old := heartbeatDBTimeout
	heartbeatDBTimeout = 150 * time.Millisecond
	t.Cleanup(func() { heartbeatDBTimeout = old })

	w, took := pingWith(t, func(ctx context.Context) (sqlc.RecordHeartbeatRow, error) {
		<-ctx.Done() // a database that never answers
		return sqlc.RecordHeartbeatRow{}, ctx.Err()
	})
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Less(t, took, 2*time.Second, "the request must not wait for nginx's 10 s timeout")
}

func TestPing_RetriesOnceWhenTheRequestNeverReachedTheDatabase(t *testing.T) {
	var calls atomic.Int32
	id := uuid.New()
	w, _ := pingWith(t, func(context.Context) (sqlc.RecordHeartbeatRow, error) {
		if calls.Add(1) == 1 {
			return sqlc.RecordHeartbeatRow{}, unsentErr{} // e.g. a pooled connection that died while idle
		}
		return sqlc.RecordHeartbeatRow{ID: id, Status: sqlc.MonitorStatusActive}, nil
	})
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, int32(2), calls.Load())
}

func TestPing_DoesNotRetryErrorsThatMayHaveReachedTheDatabase(t *testing.T) {
	var records atomic.Int32
	hb := &HeartbeatHandler{Queries: &mockHeartbeatQuerier{
		recordHeartbeatFn: func(context.Context, uuid.UUID) (sqlc.RecordHeartbeatRow, error) {
			records.Add(1)
			return sqlc.RecordHeartbeatRow{}, &pgconn.PgError{Code: "08006"} // may have been sent
		},
		getMonitorStatusByAPIKeyFn: func(context.Context, uuid.UUID) (string, error) {
			return sqlc.MonitorStatusActive, nil
		},
	}}
	w := httptest.NewRecorder()
	hb.Ping(w, bearerReq(http.MethodPost, "/api/heartbeat", uuid.New().String()))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, int32(1), records.Load(), "a statement that may have committed is not blindly re-run")
}

func TestIsDBUnavailable_Nil(t *testing.T) {
	assert.False(t, isDBUnavailable(nil))
}
