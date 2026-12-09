package lambdaevent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"

	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// JobDispatchFunc runs the job named name with its JSON payload (the
// signature of (*job.Registry).Dispatch, returned by app.NewWorker).
type JobDispatchFunc func(ctx context.Context, name string, body []byte) error

// ErrJobFailed is returned by SQSHandler.RunOne when the job failed (the
// reason is logged).
var ErrJobFailed = errors.New("job failed")

// SQSHandler turns an SQS batch into one dispatch per record and reports
// partial batch failures. The event source mapping must enable
// ReportBatchItemFailures (infra/ does), otherwise a single failure would
// retry the whole batch.
//
// Per record:
//   - the job name is the "job" message attribute; the body is the payload;
//   - the "request_id" attribute (the request that enqueued the job) is put
//     on the context, so the job's logs carry the originating request ID;
//     without it, the Lambda request ID is used;
//   - an error or a panic fails that record only: its message ID is
//     returned in BatchItemFailures and SQS redelivers it (then moves it to
//     the dead-letter queue after maxReceiveCount); the others are deleted.
//
// Records are processed one by one, in order, and the response must reach
// Lambda before the invocation's deadline (the function timeout): an
// invocation killed at its timeout returns no response, and SQS then
// redelivers the whole batch, records that succeeded included. So
// DeadlineReserve is kept free:
//
//   - each record runs with a context whose deadline is the invocation's
//     minus the reserve (a job that waits on its context, like every
//     database call, stops there and fails);
//   - a job that ignores its context is abandoned at the invocation
//     deadline minus half the reserve: the record fails and Handle moves on
//     (the job's goroutine may still finish later; jobs are idempotent);
//   - a record is not started when less than the reserve is left; it and
//     the rest are reported as failed and redelivered.
type SQSHandler struct {
	dispatch JobDispatchFunc
	log      *slog.Logger
	reserve  time.Duration
}

// DeadlineReserve is the time an adapter keeps free before the Lambda
// invocation deadline to stop its work and still answer (SQS: report the
// batch result; Scheduler and API: log the failure and return).
const DeadlineReserve = 10 * time.Second

// NewSQSHandler returns an SQSHandler.
func NewSQSHandler(dispatch JobDispatchFunc, log *slog.Logger) *SQSHandler {
	return &SQSHandler{dispatch: dispatch, log: log, reserve: DeadlineReserve}
}

// WithDeadlineReserve replaces DeadlineReserve (tests use a short one).
func (h *SQSHandler) WithDeadlineReserve(d time.Duration) *SQSHandler {
	h.reserve = d
	return h
}

// StartSQS serves dispatch as an SQS-triggered Lambda function. It never
// returns.
func StartSQS(dispatch JobDispatchFunc, log *slog.Logger) {
	lambda.Start(NewSQSHandler(dispatch, log).Handle)
}

// Handle is the Lambda handler function. It never returns an error: an
// error would fail (and redeliver) the whole batch.
func (h *SQSHandler) Handle(ctx context.Context, ev events.SQSEvent) (events.SQSEventResponse, error) {
	resp := events.SQSEventResponse{BatchItemFailures: []events.SQSBatchItemFailure{}}
	for _, rec := range ev.Records {
		if err := h.handleRecord(ctx, rec); err != nil {
			resp.BatchItemFailures = append(resp.BatchItemFailures, events.SQSBatchItemFailure{ItemIdentifier: rec.MessageId})
		}
	}
	return resp, nil
}

func (h *SQSHandler) handleRecord(ctx context.Context, rec events.SQSMessage) error {
	name := stringAttr(rec, jobqueue.AttrJob)
	requestID := stringAttr(rec, jobqueue.AttrRequestID)
	if requestID == "" {
		requestID = invocationID(ctx, "job")
	}
	ctx = logger.WithRequestID(ctx, requestID)
	attrs := []any{
		slog.String("job", name),
		slog.String("message_id", rec.MessageId),
		slog.String("receive_count", rec.Attributes["ApproximateReceiveCount"]),
	}

	rctx, cancel, err := withReserve(ctx, h.reserve)
	if err != nil {
		h.log.ErrorContext(ctx, "job not attempted: invocation is out of time", append(attrs, slog.Any("error", err))...)
		return err
	}
	defer cancel()
	if name == "" {
		err := fmt.Errorf("message has no %q attribute", jobqueue.AttrJob)
		h.log.ErrorContext(ctx, "job failed", append(attrs, slog.Any("error", err))...)
		return err
	}

	start := time.Now()
	err = h.dispatchBounded(ctx, rctx, name, []byte(rec.Body))
	attrs = append(attrs, slog.Duration("duration", time.Since(start)))
	if err != nil {
		h.log.ErrorContext(ctx, "job failed", append(attrs, slog.Any("error", err))...)
		return err
	}
	h.log.InfoContext(ctx, "job done", attrs...)
	return nil
}

// errAbandoned is the error of a job that did not return by its deadline.
var errAbandoned = errors.New("did not return by its deadline and was abandoned (does it pass its ctx on?)")

// dispatchBounded runs the job with rctx (see runWithin).
func (h *SQSHandler) dispatchBounded(ctx, rctx context.Context, name string, body []byte) error {
	return runWithin(ctx, rctx, h.reserve, func(ctx context.Context) error {
		return h.dispatchRecovering(ctx, name, body)
	})
}

// runWithin runs fn with rctx (from withReserve) and waits for it until
// ctx's deadline minus half the reserve; a fn still running then is
// abandoned (errAbandoned). Without a deadline (local runs, inline mode)
// it simply calls fn.
func runWithin(ctx, rctx context.Context, reserve time.Duration, fn func(context.Context) error) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return fn(rctx)
	}
	done := make(chan error, 1)
	go func() { done <- fn(rctx) }()
	giveUp := time.NewTimer(time.Until(deadline.Add(-reserve / 2)))
	defer giveUp.Stop()
	select {
	case err := <-done:
		return err
	case <-giveUp.C:
		return errAbandoned
	}
}

// withReserve returns ctx bounded to its deadline minus reserve, or an
// error when less than reserve is left. A context without a deadline is
// returned as is.
func withReserve(ctx context.Context, reserve time.Duration) (context.Context, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}, nil
	}
	if left := time.Until(deadline); left < reserve {
		return nil, nil, fmt.Errorf("%s left before the invocation deadline, less than the %s reserve", left.Round(time.Millisecond), reserve)
	}
	rctx, cancel := context.WithDeadline(ctx, deadline.Add(-reserve))
	return rctx, cancel, nil
}

// dispatchRecovering turns a panic in the handler into an error, so one bad
// record does not take down the batch.
func (h *SQSHandler) dispatchRecovering(ctx context.Context, name string, body []byte) (err error) {
	defer func() {
		if p := recover(); p != nil {
			h.log.ErrorContext(ctx, "job panicked", slog.String("job", name), slog.Any("panic", p), slog.String("stack", string(debug.Stack())))
			err = fmt.Errorf("job %q panicked: %v", name, p)
		}
	}()
	return h.dispatch(ctx, name, body)
}

func stringAttr(rec events.SQSMessage, key string) string {
	if a, ok := rec.MessageAttributes[key]; ok && a.StringValue != nil {
		return *a.StringValue
	}
	return ""
}

// NewSQSMessage builds the SQS record that SQS would deliver for m (as the
// inline enqueuer and local runs need it).
func NewSQSMessage(m jobqueue.Message) events.SQSMessage {
	attrs := map[string]events.SQSMessageAttribute{
		jobqueue.AttrJob: {DataType: "String", StringValue: &m.Job},
	}
	if m.RequestID != "" {
		id := m.RequestID
		attrs[jobqueue.AttrRequestID] = events.SQSMessageAttribute{DataType: "String", StringValue: &id}
	}
	return events.SQSMessage{
		MessageId:         "inline-" + newUUID(),
		Body:              string(m.Body),
		Attributes:        map[string]string{"ApproximateReceiveCount": "1"},
		MessageAttributes: attrs,
		EventSource:       "inline",
	}
}

// RunOne runs m through Handle as a batch of one, as SQS would deliver it,
// and returns ErrJobFailed if the record failed (the reason is logged).
func (h *SQSHandler) RunOne(ctx context.Context, m jobqueue.Message) error {
	resp, err := h.Handle(ctx, events.SQSEvent{Records: []events.SQSMessage{NewSQSMessage(m)}})
	if err != nil {
		return err
	}
	if len(resp.BatchItemFailures) > 0 {
		return fmt.Errorf("job %q: %w", m.Job, ErrJobFailed)
	}
	return nil
}
