package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"watchemgo/encrypt"
)

// ptr returns a pointer to v. Useful for building test structs with optional fields.
func ptr[T any](v T) *T { return &v }

// serve runs handler on req and returns the recorded response.
func serve(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// encryptToken encrypts s the way stored OAuth and bot tokens are.
func encryptToken(t *testing.T, s string) string {
	t.Helper()
	enc, err := encrypt.Encrypt([]byte(s))
	require.NoError(t, err)
	return enc
}

// fakeTx is a pgx.Tx that records what ran and how it ended. Only Exec,
// QueryRow, Commit and Rollback are implemented; other methods panic (test bug).
type fakeTx struct {
	pgx.Tx
	queryRowFn func(call int) pgx.Row // nil = a row whose Scan returns scanErr
	execFn     func(sql string) error // nil = return execErr
	execErr    error
	scanErr    error
	commitErr  error

	order      []string // "exec"/"queryRow" in the order they ran
	execs      int
	queryRows  int
	committed  bool
	rolledBack bool
}

func (f *fakeTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	f.order = append(f.order, "exec")
	f.execs++
	if f.execFn != nil {
		return pgconn.CommandTag{}, f.execFn(sql)
	}
	return pgconn.CommandTag{}, f.execErr
}

func (f *fakeTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	f.order = append(f.order, "queryRow")
	f.queryRows++
	if f.queryRowFn != nil {
		return f.queryRowFn(f.queryRows)
	}
	err := f.scanErr
	return &mockRow{scanFn: func(...any) error { return err }}
}

func (f *fakeTx) Commit(_ context.Context) error {
	f.committed = f.commitErr == nil
	return f.commitErr
}

func (f *fakeTx) Rollback(_ context.Context) error {
	f.rolledBack = true
	return nil
}

// mockRow satisfies pgx.Row.
type mockRow struct {
	scanFn func(dest ...any) error
}

func (r *mockRow) Scan(dest ...any) error { return r.scanFn(dest...) }

// mockTxBeginner satisfies TxBeginner.
type mockTxBeginner struct {
	beginFn func(ctx context.Context) (pgx.Tx, error)
}

func (m *mockTxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	return m.beginFn(ctx)
}
