package handlers

import (
	"context"

	"github.com/jackc/pgx/v5"

	"watchemgo/db/sqlc"
)

// TxRunner runs a unit of work atomically. The work receives a querier of
// type Q, the same interface the calling handler already depends on (Querier,
// HeartbeatQuerier, ProviderQuerier, ...), bound to the transaction. If work
// returns an error, nothing it wrote is kept and the error is returned
// unchanged.
//
// Production uses PgTx; handler unit tests use a pass-through adapter that
// runs the work against their mock querier and records the outcome.
type TxRunner[Q any] interface {
	RunInTx(ctx context.Context, work func(q Q) error) error
}

// TxBeginner abstracts transaction creation. *pgxpool.Pool satisfies this.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PgTx is the PostgreSQL TxRunner: it begins a transaction on db, hands work
// a transaction-bound querier, and commits only if work returns nil. Any error
// or panic rolls back.
type PgTx[Q any] struct {
	db   TxBeginner
	bind func(*sqlc.Queries) Q
}

// NewPgTx returns a PgTx over db. bind narrows the transaction-bound
// *sqlc.Queries to the handler's querier interface, normally
// func(q *sqlc.Queries) Querier { return q }.
func NewPgTx[Q any](db TxBeginner, bind func(*sqlc.Queries) Q) *PgTx[Q] {
	return &PgTx[Q]{db: db, bind: bind}
}

// RunInTx implements TxRunner.
func (p *PgTx[Q]) RunInTx(ctx context.Context, work func(q Q) error) error {
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return err
	}
	// A no-op after a successful Commit; otherwise (error or panic) it
	// discards everything work wrote.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := work(p.bind(sqlc.New(tx))); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
