// Package app calls concrete implementations (no interface involved).
package app

import (
	"context"

	"example.com/app/internal/domain"
	"example.com/app/internal/platform/jobqueue"
)

// DB implements TxRunner without importing service (like pg.DB).
type DB struct{}

func (*DB) Run(ctx context.Context, fn func(ctx context.Context) error) error { return fn(ctx) }

// Other has methods with the same names but other signatures: it is not a
// TxRunner nor a JobEnqueuer.
type Other struct{}

func (Other) Run(fn func() error) error                      { return fn() }
func (Other) Enqueue(ctx context.Context, name string) error { return nil }

func Concrete(ctx context.Context, db *DB, q *jobqueue.SQS) error {
	return db.Run(ctx, func(ctx context.Context) error {
		return q.Enqueue(ctx, domain.IndexNoteJob{}) // want `txenqueue: Enqueue inside`
	})
}

func NotATxRunner(ctx context.Context, o Other, q *jobqueue.SQS) error {
	return o.Run(func() error {
		_ = o.Enqueue(ctx, "x")
		return q.Enqueue(ctx, domain.IndexNoteJob{}) // not inside a TxRunner.Run
	})
}

func NotAJobEnqueuer(ctx context.Context, db *DB, o Other) error {
	return db.Run(ctx, func(ctx context.Context) error {
		return o.Enqueue(ctx, "x") // not JobEnqueuer.Enqueue
	})
}
