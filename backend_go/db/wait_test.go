package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsUnavailable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"time limit", context.DeadlineExceeded, true},
		{"wrapped time limit", fmt.Errorf("query: %w", context.DeadlineExceeded), true},
		{"network error", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, true},
		{"connection exception", &pgconn.PgError{Code: "08006"}, true},
		{"starting up", &pgconn.PgError{Code: "57P03"}, true},
		{"admin shutdown", &pgconn.PgError{Code: "57P01"}, true},
		{"crash shutdown", &pgconn.PgError{Code: "57P02"}, true},
		{"too many connections", &pgconn.PgError{Code: "53300"}, true},
		{"wrong password", &pgconn.PgError{Code: "28P01"}, false},
		{"missing database", &pgconn.PgError{Code: "3D000"}, false},
		{"SQL error", &pgconn.PgError{Code: "42601"}, false},
		{"plain error", errors.New("connection refused"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, IsUnavailable(tc.err)) })
	}
}

// freePort returns a localhost port with nothing listening on it.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

func TestWaitForConnection_KeepsWaitingWhileRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	err := waitForConnection(ctx, "postgres://u:p@"+freePort(t)+"/db?sslmode=disable", 20*time.Millisecond, 50*time.Millisecond, time.Hour)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded, "it gave up only because we stopped it")
}

func TestWaitForConnection_RejectsABadURLAtOnce(t *testing.T) {
	err := WaitForConnection(context.Background(), "::not a url::")
	require.Error(t, err)
}

// proxyTo accepts on addr once started and forwards to target, like a
// database that comes up late.
func proxyTo(t *testing.T, addr, target string) {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				s, err := net.Dial("tcp", target)
				if err != nil {
					_ = c.Close()
					return
				}
				go func() { _, _ = io.Copy(s, c); _ = s.Close() }()
				_, _ = io.Copy(c, s)
				_ = c.Close()
			}()
		}
	}()
}

func TestWaitForConnection_ConnectsOnceTheDatabaseComesUp(t *testing.T) {
	target, err := url.Parse(testDatabaseURL(t))
	require.NoError(t, err)
	late := freePort(t)
	viaLate := *target
	viaLate.Host = late

	time.AfterFunc(300*time.Millisecond, func() { proxyTo(t, late, target.Host) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, waitForConnection(ctx, viaLate.String(), 50*time.Millisecond, 100*time.Millisecond, time.Hour))
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond, "it really waited for the database")
}

func TestWaitForConnection_WrongPasswordFailsFast(t *testing.T) {
	target, err := url.Parse(testDatabaseURL(t))
	require.NoError(t, err)
	target.User = url.UserPassword(target.User.Username(), "definitely-not-the-password")
	start := time.Now()
	err = WaitForConnection(context.Background(), target.String())
	require.Error(t, err, "a configuration mistake must not wait forever")
	assert.Less(t, time.Since(start), 5*time.Second)
}
