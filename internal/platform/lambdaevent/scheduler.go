package lambdaevent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// CronDispatchFunc runs the cron named name for scheduledTime (the
// signature of (*cron.Registry).Dispatch, returned by app.NewCron).
type CronDispatchFunc func(ctx context.Context, name string, scheduledTime time.Time) error

// SchedulerInput is the event the cron Lambda receives. EventBridge
// Scheduler delivers the schedule target's Input as is (no envelope), and
// infra/ (k.addCron) always sets it to
//
//	{"cron":"<name>","scheduled_time":"<aws.scheduler.scheduled-time>"}
//
// where Scheduler replaces the placeholder with the scheduled time
// (RFC 3339). For a manual invocation, scheduled_time may be omitted: the
// current time is used.
type SchedulerInput struct {
	Cron          string `json:"cron"`
	ScheduledTime string `json:"scheduled_time,omitempty"`
}

// SchedulerHandler decodes a SchedulerInput and runs the cron.
type SchedulerHandler struct {
	dispatch CronDispatchFunc
	log      *slog.Logger
	now      func() time.Time
	reserve  time.Duration
}

// NewSchedulerHandler returns a SchedulerHandler.
func NewSchedulerHandler(dispatch CronDispatchFunc, log *slog.Logger) *SchedulerHandler {
	return &SchedulerHandler{dispatch: dispatch, log: log, now: time.Now, reserve: DeadlineReserve}
}

// WithDeadlineReserve replaces DeadlineReserve (tests use a short one).
func (h *SchedulerHandler) WithDeadlineReserve(d time.Duration) *SchedulerHandler {
	h.reserve = d
	return h
}

// StartScheduler serves dispatch as the Lambda function EventBridge
// Scheduler invokes. It never returns.
func StartScheduler(dispatch CronDispatchFunc, log *slog.Logger) {
	lambda.Start(NewSchedulerHandler(dispatch, log))
}

// Invoke implements lambda.Handler. A malformed input, an unknown cron and
// a failing cron are invocation errors (Scheduler retries per the
// schedule's retry policy).
func (h *SchedulerHandler) Invoke(ctx context.Context, payload []byte) ([]byte, error) {
	in, at, err := h.decode(payload)
	if err != nil {
		ctx = logger.WithRequestID(ctx, invocationID(ctx, "cron"))
		h.log.ErrorContext(ctx, "cron input rejected", slog.String("input", string(payload)), slog.Any("error", err))
		return nil, err
	}
	if err := h.Run(ctx, in.Cron, at); err != nil {
		return nil, err
	}
	return []byte("null"), nil
}

func (h *SchedulerHandler) decode(payload []byte) (SchedulerInput, time.Time, error) {
	var in SchedulerInput
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return in, time.Time{}, fmt.Errorf("lambdaevent: cron input %q is not {\"cron\":\"<name>\",\"scheduled_time\":\"<RFC 3339>\"}: %w", payload, err)
	}
	if in.Cron == "" {
		return in, time.Time{}, fmt.Errorf("lambdaevent: cron input %q has no \"cron\" name", payload)
	}
	if in.ScheduledTime == "" {
		return in, h.now(), nil
	}
	at, err := time.Parse(time.RFC3339, in.ScheduledTime)
	if err != nil {
		return in, time.Time{}, fmt.Errorf("lambdaevent: cron %q: scheduled_time %q is not RFC 3339: %w", in.Cron, in.ScheduledTime, err)
	}
	return in, at, nil
}

// Run runs one cron with a request ID on the context (the Lambda request
// ID, or a fresh one outside Lambda) and logs the outcome. cmd/cron calls it
// directly for `go run ./cmd/cron <name>`.
//
// In Lambda the cron's context ends DeadlineReserve before the invocation
// deadline, and a cron that ignores it is abandoned at half the reserve,
// so a timeout is logged as "cron failed" (ERROR) and returned as the
// invocation error instead of the function being killed silently.
func (h *SchedulerHandler) Run(ctx context.Context, name string, scheduledTime time.Time) error {
	ctx = logger.WithRequestID(ctx, invocationID(ctx, "cron"))
	attrs := []any{slog.String("cron", name), slog.Time("scheduled_time", scheduledTime.UTC())}
	start := time.Now()
	rctx, cancel, err := withReserve(ctx, h.reserve)
	if err == nil {
		defer cancel()
		err = runWithin(ctx, rctx, h.reserve, func(ctx context.Context) error {
			return h.dispatch(ctx, name, scheduledTime)
		})
	}
	attrs = append(attrs, slog.Duration("duration", time.Since(start)))
	if err != nil {
		h.log.ErrorContext(ctx, "cron failed", append(attrs, slog.Any("error", err))...)
		return err
	}
	h.log.InfoContext(ctx, "cron done", attrs...)
	return nil
}
