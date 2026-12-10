package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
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

// recordingTx is the test TxRunner. It runs the work against the test's own
// mock querier (there is no database, so nothing is actually undone) and
// records how the unit of work ended, so tests assert the outcome — committed
// or rolled back — rather than the statements a real transaction would see.
type recordingTx[Q any] struct {
	q         Q
	beginErr  error // returned before work runs, as if Begin failed
	commitErr error // returned after work succeeds, as if Commit failed

	mu        sync.Mutex // concurrency tests share one handler
	runs      int        // units of work started
	commits   int
	rollbacks int
}

// txFor returns a recordingTx that hands work q.
func txFor[Q any](q Q) *recordingTx[Q] { return &recordingTx[Q]{q: q} }

func (r *recordingTx[Q]) RunInTx(_ context.Context, work func(Q) error) error {
	if r.beginErr != nil {
		return r.beginErr
	}
	r.count(&r.runs)
	if err := work(r.q); err != nil {
		r.count(&r.rollbacks)
		return err
	}
	if r.commitErr != nil {
		r.count(&r.rollbacks) // a failed COMMIT leaves the transaction rolled back
		return r.commitErr
	}
	r.count(&r.commits)
	return nil
}

func (r *recordingTx[Q]) count(n *int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*n++
}

// assertRolledBack checks the only unit of work ran and was rolled back.
func (r *recordingTx[Q]) assertRolledBack(t *testing.T) {
	t.Helper()
	assert.Equal(t, 1, r.runs, "exactly one unit of work")
	assert.Equal(t, 0, r.commits, "must not commit")
	assert.Equal(t, 1, r.rollbacks, "must roll back")
}

// assertCommitted checks the only unit of work ran and was committed.
func (r *recordingTx[Q]) assertCommitted(t *testing.T) {
	t.Helper()
	assert.Equal(t, 1, r.runs, "exactly one unit of work")
	assert.Equal(t, 1, r.commits, "must commit")
	assert.Equal(t, 0, r.rollbacks, "must not roll back")
}
