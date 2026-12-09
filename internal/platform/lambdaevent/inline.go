package lambdaevent

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
)

// InlineEnqueuer implements service.JobEnqueuer for local development
// (JOB_MODE=inline; compose has no SQS). Enqueue builds the SQS record the
// worker would receive (same body and attributes) and runs it through the
// same SQSHandler and dispatcher, so name dispatch, payload decoding,
// request-ID propagation, panic recovery and failure reporting all execute
// locally.
//
// Semantics:
//   - Synchronous: Enqueue returns after the job has run, so a local
//     request that enqueues a job logs the job's work before its own access
//     log line, and tests are deterministic. (On SQS the job runs later, in
//     another process.)
//   - The job runs with context.WithoutCancel(ctx): it keeps the request ID
//     (and other values) but is not cancelled when the request ends.
//   - A failing job does NOT fail Enqueue (the HTTP request that enqueued it
//     still succeeds, as it would with SQS): the failure is logged at ERROR
//     ("job failed", then "inline job failed"). It is not retried; on SQS
//     it would be redelivered and then dead-lettered.
//   - Enqueue does fail for an invalid payload or a job without a registered
//     handler, like jobqueue.SQS: that is a wiring bug, not a job failure.
//
// Mind the construction cycle (enqueuer → dispatcher → job handlers →
// services → enqueuer): create the registry first, build the enqueuer and
// the services with it, then register the handlers. internal/app does this.
type InlineEnqueuer struct {
	h   *SQSHandler
	has func(name string) bool
	log *slog.Logger
}

// NewInlineEnqueuer returns an InlineEnqueuer running jobs with dispatch.
// has reports whether a job name is registered ((*job.Registry).Has); it is
// consulted on every Enqueue, so handlers may be registered after the
// enqueuer is built.
func NewInlineEnqueuer(dispatch JobDispatchFunc, has func(name string) bool, log *slog.Logger) *InlineEnqueuer {
	return &InlineEnqueuer{h: NewSQSHandler(dispatch, log), has: has, log: log}
}

// Enqueue runs the job now. See InlineEnqueuer for the semantics.
func (e *InlineEnqueuer) Enqueue(ctx context.Context, p domain.JobPayload) error {
	m, err := jobqueue.Encode(ctx, p)
	if err != nil {
		return err
	}
	if !e.has(m.Job) {
		return fmt.Errorf("lambdaevent: job %q has no registered handler (register it in internal/app/jobs.go)", m.Job)
	}
	if err := e.h.RunOne(context.WithoutCancel(ctx), m); err != nil {
		e.log.ErrorContext(ctx, "inline job failed; JOB_MODE=inline does not retry (on SQS the message would be redelivered, then dead-lettered)",
			slog.String("job", m.Job), slog.Any("error", err))
	}
	return nil
}
