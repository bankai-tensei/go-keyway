// Package service: the template copied under another module path.
package service

import (
	"context"

	"example.com/acme/internal/domain"
)

type TxRunner interface {
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

type JobEnqueuer interface {
	Enqueue(ctx context.Context, p domain.JobPayload) error
}

func Ping(ctx context.Context, tx TxRunner, jobs JobEnqueuer) error {
	return tx.Run(ctx, func(ctx context.Context) error {
		return jobs.Enqueue(ctx, domain.PingJob{}) // want `txenqueue: Enqueue inside`
	})
}
