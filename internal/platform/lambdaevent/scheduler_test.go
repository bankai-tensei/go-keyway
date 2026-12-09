package lambdaevent_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/lambdacontext"

	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

func TestSchedulerHandler(t *testing.T) {
	type call struct {
		name      string
		at        time.Time
		requestID string
	}
	var calls []call
	dispatch := func(ctx context.Context, name string, at time.Time) error {
		calls = append(calls, call{name, at, logger.RequestID(ctx)})
		if name == "broken" {
			return errors.New("boom")
		}
		return nil
	}
	var logs bytes.Buffer
	h := lambdaevent.NewSchedulerHandler(dispatch, logger.New(&logs, slog.LevelDebug))
	ctx := lambdacontext.NewContext(t.Context(), &lambdacontext.LambdaContext{AwsRequestID: "lambda-req"})

	// Exactly what infra/ sets as the schedule's Input, after Scheduler
	// substituted <aws.scheduler.scheduled-time>.
	out, err := h.Invoke(ctx, []byte(`{"cron":"cleanup","scheduled_time":"2026-12-03T10:00:00Z"}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "null" {
		t.Errorf("response = %s", out)
	}
	want := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	if len(calls) != 1 || calls[0].name != "cleanup" || !calls[0].at.Equal(want) || calls[0].requestID != "lambda-req" {
		t.Fatalf("calls = %+v", calls)
	}

	// Manual invocation without scheduled_time: now.
	before := time.Now()
	if _, err := h.Invoke(ctx, []byte(`{"cron":"cleanup"}`)); err != nil {
		t.Fatal(err)
	}
	if at := calls[1].at; at.Before(before) || at.After(time.Now()) {
		t.Errorf("scheduled time without input = %v", at)
	}

	// A failing cron fails the invocation (Scheduler retries).
	if _, err := h.Invoke(ctx, []byte(`{"cron":"broken"}`)); err == nil {
		t.Error("failing cron: want error")
	}

	for _, bad := range []string{
		``,
		`{}`,
		`{"cron":""}`,
		`{"name":"cleanup"}`, // unknown field (typo) is rejected
		`{"cron":"cleanup","scheduled_time":"yesterday"}`,
		`{"cron":"cleanup","scheduled_time":"<aws.scheduler.scheduled-time>"}`, // placeholder not substituted
		`["cleanup"]`,
	} {
		n := len(calls)
		if _, err := h.Invoke(ctx, []byte(bad)); err == nil {
			t.Errorf("input %q: want error", bad)
		}
		if len(calls) != n {
			t.Errorf("input %q was dispatched", bad)
		}
	}
	if !strings.Contains(logs.String(), `"cron input rejected"`) || !strings.Contains(logs.String(), `"cron failed"`) {
		t.Errorf("logs:\n%s", logs.String())
	}
}

// A cron that runs into the Lambda timeout must still be logged as failed
// (ERROR "cron failed") instead of being killed silently.
func TestSchedulerKeepsDeadlineReserve(t *testing.T) {
	const reserve = 400 * time.Millisecond
	for _, tt := range []struct {
		name string
		run  func(ctx context.Context) error
	}{
		{"cron honours ctx", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }},
		{"cron ignores ctx", func(context.Context) error { time.Sleep(3 * time.Second); return nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			deadline := time.Now().Add(reserve + 300*time.Millisecond)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			h := lambdaevent.NewSchedulerHandler(func(ctx context.Context, _ string, _ time.Time) error { return tt.run(ctx) },
				logger.New(&logs, slog.LevelInfo)).WithDeadlineReserve(reserve)
			_, err := h.Invoke(ctx, []byte(`{"cron":"cleanup","scheduled_time":"2026-12-03T10:00:00Z"}`))
			if err == nil {
				t.Fatal("Invoke = nil, want the timeout as an invocation error")
			}
			if time.Now().After(deadline) {
				t.Fatal("Invoke returned after the invocation deadline; Lambda would have killed it without a log line")
			}
			if !strings.Contains(logs.String(), `"level":"ERROR","msg":"cron failed"`) {
				t.Errorf("no ERROR cron failed line:\n%s", logs.String())
			}
		})
	}
}

func TestSchedulerRunOutsideLambdaGetsARequestID(t *testing.T) {
	var id string
	h := lambdaevent.NewSchedulerHandler(func(ctx context.Context, _ string, _ time.Time) error {
		id = logger.RequestID(ctx)
		return nil
	}, logger.New(&bytes.Buffer{}, slog.LevelInfo))
	if err := h.Run(t.Context(), "cleanup", time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "cron-") {
		t.Errorf("request ID = %q, want cron-<uuid>", id)
	}
}
