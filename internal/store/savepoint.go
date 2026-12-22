package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// InSavepoint runs fn in a savepoint of q's transaction: when fn fails, what it wrote is rolled
// back and the transaction stays usable, so the caller may answer the failure and go on. Outside
// a transaction fn runs as it is. Written by hand; sqlc leaves this file alone.
func (q *Queries) InSavepoint(ctx context.Context, fn func(q *Queries) error) error {
	tx, ok := q.db.(pgx.Tx)
	if !ok {
		return fn(q)
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(q.WithTx(sp)); err != nil {
		_ = sp.Rollback(context.WithoutCancel(ctx))
		return err
	}
	return sp.Commit(ctx)
}
