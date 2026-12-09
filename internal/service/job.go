package service

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// JobEnqueuer queues an asynchronous job. internal/app injects it into the
// services that need it (pass it to New<Resource>Service, like TxRunner).
//
// Call Enqueue only AFTER TxRunner.Run has returned successfully, never
// inside the function passed to Run: Run retries that function on an
// optimistic-concurrency conflict, so an Enqueue inside it would send the
// job once per attempt, including for attempts that were rolled back.
//
//	if err := s.tx.Run(ctx, func(ctx context.Context) error { ... }); err != nil {
//		return domain.Note{}, err
//	}
//	if err := s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: item.ID}); err != nil { ... }
//
// Delivery is at least once (SQS), so job handlers must be idempotent, and
// payloads carry IDs only (see domain.JobPayload). Enqueue fails for a job
// that has no registered handler.
//
// Implementations (internal/platform): jobqueue.SQS sends to the job's SQS
// queue (JOB_MODE=sqs, on AWS); lambdaevent.InlineEnqueuer runs the job
// synchronously in-process through the same dispatcher as the worker
// (JOB_MODE=inline, the default for local development; a failing job is
// logged, not returned).
type JobEnqueuer interface {
	Enqueue(ctx context.Context, p domain.JobPayload) error
}
