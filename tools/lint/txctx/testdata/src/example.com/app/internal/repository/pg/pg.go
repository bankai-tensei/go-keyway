// Package pg calls Run on a concrete type that implements TxRunner without
// importing internal/service (like pg.DB in its tests).
package pg

import "context"

type DB struct{}

func (db *DB) Run(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) }

func (db *DB) do(ctx context.Context, op string, fn func() error) error { return fn() }

func Increment(ctx context.Context, db *DB) error {
	return db.Run(ctx, func(ctx context.Context) error {
		// The closure passed to do uses the transaction's ctx: fine.
		return db.do(ctx, "counter.increment", func() error {
			_ = ctx
			return nil
		})
	})
}

func IncrementBad(outer context.Context, db *DB) error {
	return db.Run(outer, func(ctx context.Context) error {
		return db.do(outer, "counter.increment", func() error { return nil }) // want `txctx: outer is a context from outside`
	})
}
