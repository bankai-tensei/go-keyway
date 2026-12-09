package lambdaevent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambdacontext"

	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

func str(s string) *string { return &s }

func record(id, job, body, requestID string) events.SQSMessage {
	attrs := map[string]events.SQSMessageAttribute{}
	if job != "" {
		attrs[jobqueue.AttrJob] = events.SQSMessageAttribute{DataType: "String", StringValue: str(job)}
	}
	if requestID != "" {
		attrs[jobqueue.AttrRequestID] = events.SQSMessageAttribute{DataType: "String", StringValue: str(requestID)}
	}
	return events.SQSMessage{MessageId: id, Body: body, MessageAttributes: attrs, Attributes: map[string]string{"ApproximateReceiveCount": "2"}}
}

func failedIDs(resp events.SQSEventResponse) []string {
	var ids []string
	for _, f := range resp.BatchItemFailures {
		ids = append(ids, f.ItemIdentifier)
	}
	return ids
}

// logLines decodes the JSON log records written to buf.
func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func TestSQSPartialBatchFailure(t *testing.T) {
	var logs bytes.Buffer
	var ran []string
	dispatch := func(_ context.Context, name string, body []byte) error {
		ran = append(ran, name+":"+string(body))
		switch name {
		case "fails":
			return errors.New("boom")
		case "panics":
			panic("kaboom")
		}
		return nil
	}
	h := lambdaevent.NewSQSHandler(dispatch, logger.New(&logs, slog.LevelDebug))
	resp, err := h.Handle(t.Context(), events.SQSEvent{Records: []events.SQSMessage{
		record("m1", "ok", `{"n":1}`, ""),
		record("m2", "fails", `{}`, ""),
		record("m3", "panics", `{}`, ""),
		record("m4", "", `{}`, ""), // no job attribute
		record("m5", "ok", `{"n":5}`, ""),
	}})
	if err != nil {
		t.Fatalf("Handle returned %v; it must never fail the whole batch", err)
	}
	if got, want := failedIDs(resp), []string{"m2", "m3", "m4"}; !slices.Equal(got, want) {
		t.Errorf("BatchItemFailures = %v, want %v", got, want)
	}
	// The panic did not stop the records after it; the record without a job
	// name was never dispatched.
	if want := []string{`ok:{"n":1}`, "fails:{}", "panics:{}", `ok:{"n":5}`}; !slices.Equal(ran, want) {
		t.Errorf("dispatched %v, want %v", ran, want)
	}
	out := logs.String()
	for _, want := range []string{`"job panicked"`, `kaboom`, `"stack"`, `message has no \"job\" attribute`, `"job done"`} {
		if !strings.Contains(out, want) {
			t.Errorf("logs lack %s:\n%s", want, out)
		}
	}
}

func TestSQSAllSucceedReturnsEmptyFailures(t *testing.T) {
	h := lambdaevent.NewSQSHandler(func(context.Context, string, []byte) error { return nil }, logger.New(&bytes.Buffer{}, slog.LevelInfo))
	resp, _ := h.Handle(t.Context(), events.SQSEvent{Records: []events.SQSMessage{record("m1", "ok", `{}`, "")}})
	b, _ := json.Marshal(resp)
	if string(b) != `{"batchItemFailures":[]}` {
		t.Errorf("response = %s", b)
	}
}

func TestSQSRequestIDPropagation(t *testing.T) {
	var logs bytes.Buffer
	log := logger.New(&logs, slog.LevelDebug)
	var seen []string
	h := lambdaevent.NewSQSHandler(func(ctx context.Context, _ string, _ []byte) error {
		seen = append(seen, logger.RequestID(ctx))
		log.InfoContext(ctx, "handler log")
		return nil
	}, log)
	ctx := lambdacontext.NewContext(t.Context(), &lambdacontext.LambdaContext{AwsRequestID: "lambda-req"})
	if _, err := h.Handle(ctx, events.SQSEvent{Records: []events.SQSMessage{
		record("m1", "ok", `{}`, "api-req-1"),
		record("m2", "ok", `{}`, ""), // enqueued outside a request: the Lambda request ID
	}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"api-req-1", "lambda-req"}; !slices.Equal(seen, want) {
		t.Errorf("request IDs on the handler context = %v, want %v", seen, want)
	}
	for _, l := range logLines(t, &logs) {
		if l["msg"] == "handler log" || l["msg"] == "job done" {
			if id := l[logger.RequestIDKey]; id != "api-req-1" && id != "lambda-req" {
				t.Errorf("log %v has request_id %v", l["msg"], id)
			}
		}
	}
}

// The worker's invocation has a real deadline (the Lambda timeout). A slow
// record must not make Lambda kill the invocation: without a response the
// whole batch, records that succeeded included, is redelivered.
func TestSQSKeepsDeadlineReserve(t *testing.T) {
	const reserve = 400 * time.Millisecond
	records := []events.SQSMessage{record("m1", "ok", `{}`, ""), record("m2", "slow", `{}`, ""), record("m3", "ok", `{}`, "")}
	for _, tt := range []struct {
		name string
		slow func(ctx context.Context) error
	}{
		// Waits on ctx like a database call: the record's own deadline
		// (invocation deadline − reserve) stops it.
		{"handler honours ctx", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }},
		// Ignores ctx: Handle stops waiting for it and answers in time.
		{"handler ignores ctx", func(context.Context) error { time.Sleep(3 * time.Second); return nil }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			deadline := time.Now().Add(reserve + 300*time.Millisecond)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			var (
				mu  sync.Mutex
				ran []string
			)
			h := lambdaevent.NewSQSHandler(func(ctx context.Context, name string, _ []byte) error {
				mu.Lock()
				ran = append(ran, name)
				mu.Unlock()
				if name == "slow" {
					return tt.slow(ctx)
				}
				return nil
			}, logger.New(&logs, slog.LevelInfo)).WithDeadlineReserve(reserve)
			resp, err := h.Handle(ctx, events.SQSEvent{Records: records})
			if err != nil {
				t.Fatal(err)
			}
			if time.Now().After(deadline) {
				t.Fatalf("Handle returned after the invocation deadline; Lambda would have killed it")
			}
			if got, want := failedIDs(resp), []string{"m2", "m3"}; !slices.Equal(got, want) {
				t.Errorf("BatchItemFailures = %v, want %v (m1 succeeded; m2 ran out of time; m3 not started)", got, want)
			}
			mu.Lock()
			if !slices.Equal(ran, []string{"ok", "slow"}) {
				t.Errorf("ran %v, want m3 not started", ran)
			}
			mu.Unlock()
			if !strings.Contains(logs.String(), "job not attempted: invocation is out of time") {
				t.Errorf("no log line for the record that was not started:\n%s", logs.String())
			}
		})
	}
}

// A record started with less than the reserve left is not started at all.
func TestSQSDoesNotStartWithinReserve(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(100*time.Millisecond))
	defer cancel()
	calls := 0
	h := lambdaevent.NewSQSHandler(func(context.Context, string, []byte) error { calls++; return nil },
		logger.New(&bytes.Buffer{}, slog.LevelInfo)).WithDeadlineReserve(time.Second)
	resp, _ := h.Handle(ctx, events.SQSEvent{Records: []events.SQSMessage{record("m1", "ok", `{}`, "")}})
	if calls != 0 || !slices.Equal(failedIDs(resp), []string{"m1"}) {
		t.Errorf("calls = %d, failures %v; want the record reported failed without running", calls, failedIDs(resp))
	}
}

type pingJob struct {
	ID string `json:"id"`
}

func (pingJob) JobName() string { return "ping" }

type unregisteredJob struct{}

func (unregisteredJob) JobName() string { return "unregistered" }

func TestInlineEnqueuer(t *testing.T) {
	var logs bytes.Buffer
	log := logger.New(&logs, slog.LevelDebug)
	type call struct{ name, body, requestID string }
	var calls []call
	fail := false
	dispatch := func(ctx context.Context, name string, body []byte) error {
		if ctx.Err() != nil {
			t.Error("the job context must not be cancelled with the request")
		}
		calls = append(calls, call{name, string(body), logger.RequestID(ctx)})
		if fail {
			return errors.New("index unavailable")
		}
		return nil
	}
	e := lambdaevent.NewInlineEnqueuer(dispatch, func(n string) bool { return n == "ping" }, log)

	ctx, cancel := context.WithCancel(logger.WithRequestID(t.Context(), "req-9"))
	cancel() // the request is over; the job still runs
	if err := e.Enqueue(ctx, pingJob{ID: "n1"}); err != nil {
		t.Fatal(err)
	}
	if want := []call{{"ping", `{"id":"n1"}`, "req-9"}}; !slices.Equal(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}

	// A failing job is logged, not returned.
	fail = true
	if err := e.Enqueue(ctx, pingJob{}); err != nil {
		t.Errorf("Enqueue of a failing job = %v, want nil", err)
	}
	if out := logs.String(); !strings.Contains(out, `"job failed"`) || !strings.Contains(out, "inline job failed") || !strings.Contains(out, "index unavailable") {
		t.Errorf("failure not logged loudly:\n%s", out)
	}

	// An unregistered job is a wiring bug: an error, and nothing runs.
	n := len(calls)
	if err := e.Enqueue(ctx, unregisteredJob{}); err == nil || !strings.Contains(err.Error(), `"unregistered" has no registered handler`) {
		t.Errorf("unregistered job: err = %v", err)
	}
	if len(calls) != n {
		t.Error("unregistered job was dispatched")
	}
}
