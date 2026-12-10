package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// fakeTx is a pgx.Tx that records how it ended. Only Exec, Commit and
// Rollback are implemented; other methods panic (test bug).
type fakeTx struct {
	pgx.Tx
	execErr   error
	commitErr error

	execs      int
	committed  bool
	rolledBack bool
}

func (f *fakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	f.execs++
	return pgconn.CommandTag{}, f.execErr
}

func (f *fakeTx) Commit(context.Context) error {
	f.committed = f.commitErr == nil
	return f.commitErr
}

func (f *fakeTx) Rollback(context.Context) error {
	f.rolledBack = !f.committed
	return nil
}

// beginner satisfies TxBeginner, returning tx or err.
type beginner struct {
	tx  pgx.Tx
	err error
}

func (b beginner) Begin(context.Context) (pgx.Tx, error) { return b.tx, b.err }

// lockUserTx is a PgTx whose work sees the ProviderQuerier interface, as
// ProviderHandler's does; LockUser is a plain Exec, so it lands on fakeTx.
func lockUserTx(db TxBeginner) *PgTx[ProviderQuerier] {
	return NewPgTx(db, func(q *sqlc.Queries) ProviderQuerier { return q })
}

func lockUser(ctx context.Context) func(ProviderQuerier) error {
	return func(q ProviderQuerier) error { return q.LockUser(ctx, uuid.New()) }
}

func TestPgTx_CommitsWhenWorkSucceeds(t *testing.T) {
	ctx := context.Background()
	tx := &fakeTx{}

	require.NoError(t, lockUserTx(beginner{tx: tx}).RunInTx(ctx, lockUser(ctx)))

	assert.Equal(t, 1, tx.execs, "work must run on the transaction-bound querier")
	assert.True(t, tx.committed)
	assert.False(t, tx.rolledBack)
}

func TestPgTx_RollsBackAndReturnsWorkError(t *testing.T) {
	ctx := context.Background()
	tx := &fakeTx{execErr: errors.New("lock timeout")}

	err := lockUserTx(beginner{tx: tx}).RunInTx(ctx, lockUser(ctx))

	assert.EqualError(t, err, "lock timeout")
	assert.False(t, tx.committed)
	assert.True(t, tx.rolledBack)
}

func TestPgTx_BeginFailureSkipsWork(t *testing.T) {
	ran := false
	err := lockUserTx(beginner{err: errors.New("pool exhausted")}).RunInTx(context.Background(), func(ProviderQuerier) error {
		ran = true
		return nil
	})

	assert.EqualError(t, err, "pool exhausted")
	assert.False(t, ran)
}

func TestPgTx_ReturnsCommitError(t *testing.T) {
	ctx := context.Background()
	tx := &fakeTx{commitErr: errors.New("serialization failure")}

	err := lockUserTx(beginner{tx: tx}).RunInTx(ctx, lockUser(ctx))

	assert.EqualError(t, err, "serialization failure")
	assert.False(t, tx.committed)
	assert.True(t, tx.rolledBack)
}

func TestPgTx_RollsBackOnPanic(t *testing.T) {
	tx := &fakeTx{}

	assert.PanicsWithValue(t, "boom", func() {
		_ = lockUserTx(beginner{tx: tx}).RunInTx(context.Background(), func(ProviderQuerier) error {
			panic("boom")
		})
	})
	assert.False(t, tx.committed)
	assert.True(t, tx.rolledBack)
}
