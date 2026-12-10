package handlers

import (
	"context"

	"github.com/jackc/pgx/v5"

	"watchemgo/db/sqlc"
)

// TxRunner runs work atomically, handing it the handler's own querier
// interface bound to the transaction. If work returns an error, nothing it
// wrote is kept and the error is returned unchanged.
type TxRunner[Q any] interface {
	RunInTx(ctx context.Context, work func(q Q) error) error
}

// TxBeginner abstracts transaction creation. *pgxpool.Pool satisfies this.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// TxDB is a database that serves plain queries and begins transactions; the
// handler constructors take one. *pgxpool.Pool satisfies this.
type TxDB interface {
	sqlc.DBTX
	TxBeginner
}

// WithTx runs fn with a transaction-bound *sqlc.Queries and commits only if fn
// returns nil. Any error or panic rolls back; fn's error is returned unchanged.
func WithTx(ctx context.Context, db TxBeginner, fn func(*sqlc.Queries) error) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	// A no-op after a successful Commit; otherwise (error or panic) it
	// discards everything fn wrote.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(sqlc.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PgTx is the PostgreSQL TxRunner: WithTx, with the transaction-bound
// *sqlc.Queries narrowed to the handler's querier interface.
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

func (p *PgTx[Q]) RunInTx(ctx context.Context, work func(q Q) error) error {
	return WithTx(ctx, p.db, func(q *sqlc.Queries) error { return work(p.bind(q)) })
}
