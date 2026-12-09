// Package pg holds the Postgres repositories (sqlc wrappers, one file per
// resource) and the transaction / retry machinery they share (this file).
//
// Rules for repository methods (see docs/agents/transactions.md):
//
//   - Every method goes through DB.do or DB.doAffecting; never touch the
//     pool directly. They use the transaction on the context when
//     DB.Run started one, and otherwise run on the pool and retry
//     SQLSTATE 40001.
//   - Errors are mapped here only: unique violation (23505) →
//     domain.ErrConflict, no row (pgx.ErrNoRows, or zero rows affected in
//     doAffecting) → domain.ErrNotFound. 40001 is not a conflict: it is
//     retried, and surfaces only when retries are exhausted.
//   - Retried work runs more than once, so it must be idempotent.
package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
)

// uniqueViolation is SQLSTATE 23505.
const uniqueViolation = "23505"

// rollbackTimeout bounds a rollback after fn failed or ctx was cancelled.
const rollbackTimeout = 5 * time.Second

// Querier is what sqlc's generated New(db DBTX) needs. Both *pgxpool.Pool
// and pgx.Tx satisfy it; repository code receives one from DB.do.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB is the entry point of the Postgres repositories: it implements the
// service layer's TxRunner (Run) and is the only way repository methods
// reach the database (do, doAffecting).
type DB struct {
	pool  *pgxpool.Pool
	retry pgretry.Policy
	log   *slog.Logger // retries (pgretry.DoLogged); nil discards
}

// NewDB wraps the application pool (internal/platform/pgpool.New). Work
// that needed 40001 retries is logged on log: one INFO line per operation
// or transaction that then succeeded (op, attempts), one ERROR when the
// retries ran out.
func NewDB(pool *pgxpool.Pool, log *slog.Logger) *DB {
	return &DB{pool: pool, retry: pgretry.Default, log: log}
}

// retrying runs fn with 40001 retries, logged under op.
func (db *DB) retrying(ctx context.Context, op string, fn func() error) error {
	log := db.log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return pgretry.DoLogged(ctx, db.retry, log, op, func(int) error { return fn() })
}

// txKey is the context key of the transaction started by Run.
type txKey struct{}

func txFrom(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}

// Run runs fn in one REPEATABLE READ transaction (the only isolation level
// Aurora DSQL has; local Postgres uses the same so conflicts behave alike).
// Repository calls made with the ctx passed to fn join the transaction.
//
// If the transaction fails with SQLSTATE 40001 (a concurrent transaction
// won, at any statement or at commit), it is rolled back and fn runs again
// from the start, with exponential backoff and jitter, a bounded number of
// times. fn must therefore be safe to repeat: no side effects outside the
// database (send messages and enqueue jobs after Run returns).
//
// A Run inside fn joins the outer transaction instead of starting another.
// It satisfies the service layer's
//
//	type TxRunner interface { Run(ctx context.Context, fn func(ctx context.Context) error) error }
func (db *DB) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := txFrom(ctx); ok {
		return fn(ctx)
	}
	return db.retrying(ctx, "transaction", func() error {
		return db.runOnce(ctx, fn)
	})
}

func (db *DB) runOnce(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	tx, err := db.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return fmt.Errorf("pg: begin: %w", err)
	}
	rollback := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()
		_ = tx.Rollback(rctx)
	}
	defer func() {
		if p := recover(); p != nil {
			rollback()
			panic(p)
		}
		if err != nil {
			rollback()
		}
	}()
	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("pg: commit: %w", err)
	}
	return nil
}

// do runs one repository operation. op names it in errors ("notes.get").
// Inside Run it uses the transaction and does not retry (Run retries the
// whole transaction); otherwise it runs on the pool and retries 40001.
func (db *DB) do(ctx context.Context, op string, fn func(q Querier) error) error {
	if tx, ok := txFrom(ctx); ok {
		return mapError(op, fn(tx))
	}
	// mapError runs inside the retried function so that the retry log sees
	// the domain error (a business refusal after a retry logs at INFO); a
	// 40001 stays recognizable through it and is still retried.
	return db.retrying(ctx, op, func() error {
		return mapError(op, fn(db.pool))
	})
}

// doAffecting is do for statements that must change exactly one row
// (update and delete by ID): zero rows affected → domain.ErrNotFound.
func (db *DB) doAffecting(ctx context.Context, op string, fn func(q Querier) (int64, error)) error {
	return db.do(ctx, op, func(q Querier) error {
		n, err := fn(q)
		if err == nil && n == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
}

// mapError is the single place that turns database errors into domain
// errors. The original error stays in the chain for logging, and a 40001
// stays recognizable so an enclosing Run retries it.
func mapError(op string, err error) error {
	if err == nil {
		return nil
	}
	var pe *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("pg: %s: %w", op, domain.ErrNotFound)
	case errors.As(err, &pe) && pe.Code == uniqueViolation:
		return fmt.Errorf("pg: %s: %w (%w)", op, domain.ErrConflict, err)
	default:
		return fmt.Errorf("pg: %s: %w", op, err)
	}
}
