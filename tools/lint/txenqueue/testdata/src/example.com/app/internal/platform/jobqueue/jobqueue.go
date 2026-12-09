// Package jobqueue holds a concrete JobEnqueuer.
package jobqueue

import (
	"context"

	"example.com/app/internal/domain"
)

type SQS struct{}

func (*SQS) Enqueue(ctx context.Context, p domain.JobPayload) error { return nil }
