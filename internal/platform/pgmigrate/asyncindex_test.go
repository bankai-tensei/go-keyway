package pgmigrate

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// fakeIndexer scripts the database side of an async index build.
type fakeIndexer struct {
	started  bool          // createAsync starts a job
	jobErr   error         // waitForJob's result (when not blocking)
	jobBlock bool          // waitForJob blocks until ctx ends
	states   []fakeState   // indexState results, one per call (the last repeats)
	stateErr error         // indexState fails
	reads    int           // indexState calls
	dropped  []string      // dropIndex calls
	waited   time.Duration // how long waitForJob blocked
}

type fakeState struct{ exists, valid bool }

func (f *fakeIndexer) createAsync(context.Context, string) (string, bool, error) {
	return "job-1", f.started, nil
}

func (f *fakeIndexer) waitForJob(ctx context.Context, _ string) error {
	if !f.jobBlock {
		return f.jobErr
	}
	start := time.Now()
	<-ctx.Done()
	f.waited = time.Since(start)
	return ctx.Err()
}

func (f *fakeIndexer) indexState(context.Context, string) (bool, bool, error) {
	f.reads++
	if f.stateErr != nil {
		return false, false, f.stateErr
	}
	s := f.states[min(f.reads, len(f.states))-1]
	return s.exists, s.valid, nil
}

func (f *fakeIndexer) dropIndex(_ context.Context, index string) error {
	f.dropped = append(f.dropped, index)
	return nil
}

var testWait = asyncWait{Reserve: time.Second, Max: 300 * time.Millisecond, Poll: 10 * time.Millisecond}

func build(t *testing.T, ctx context.Context, f *fakeIndexer) error {
	t.Helper()
	return buildIndexAsync(ctx, f, "CREATE INDEX ASYNC IF NOT EXISTS t_idx ON t (c)", "t_idx", slog.New(slog.DiscardHandler), testWait)
}

func wantErrContaining(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want an error containing %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("err = %v, want it to contain %q", err, p)
		}
	}
}

func TestBuildIndexAsyncNewJob(t *testing.T) {
	f := &fakeIndexer{started: true}
	if err := build(t, t.Context(), f); err != nil || len(f.dropped) != 0 {
		t.Fatalf("succeeded job: err = %v, dropped %v", err, f.dropped)
	}

	f = &fakeIndexer{started: true, jobErr: errors.New("sys.wait_for_job reported failure")}
	wantErrContaining(t, build(t, t.Context(), f), "failed and the invalid index was dropped")
	if len(f.dropped) != 1 || f.dropped[0] != "t_idx" {
		t.Errorf("failed job: dropped %v, want [t_idx]", f.dropped)
	}
}

// A job still running when the wait runs out (the reserve before the
// invocation deadline) is left to finish: no drop, an error that says to
// run again, returned before the deadline itself.
func TestBuildIndexAsyncJobOutlastsWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testWait.Reserve+200*time.Millisecond)
	defer cancel()
	f := &fakeIndexer{started: true, jobBlock: true}
	err := build(t, ctx, f)
	wantErrContaining(t, err, "still running", "run `migrate up` again later")
	if len(f.dropped) != 0 {
		t.Errorf("dropped %v while the job was still running", f.dropped)
	}
	if ctx.Err() != nil {
		t.Errorf("returned after the invocation deadline (waited %s); the reserve was not kept", f.waited)
	}
}

// No job (the index exists: dirty recovery after an interrupted wait).
func TestBuildIndexAsyncExistingIndex(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		f := &fakeIndexer{states: []fakeState{{true, true}}}
		if err := build(t, t.Context(), f); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("becomes valid", func(t *testing.T) {
		f := &fakeIndexer{states: []fakeState{{true, false}, {true, false}, {true, true}}}
		if err := build(t, t.Context(), f); err != nil || f.reads != 3 {
			t.Fatalf("err = %v after %d reads, want nil after 3", err, f.reads)
		}
	})
	t.Run("stays invalid", func(t *testing.T) {
		f := &fakeIndexer{states: []fakeState{{true, false}}}
		wantErrContaining(t, build(t, t.Context(), f), "still not valid", "DROP INDEX IF EXISTS t_idx")
		if len(f.dropped) != 0 {
			t.Errorf("dropped %v: an index that may still be building must be left alone", f.dropped)
		}
	})
	t.Run("state unknown", func(t *testing.T) {
		f := &fakeIndexer{stateErr: errors.New(`relation "pg_catalog.pg_index" does not exist`)}
		wantErrContaining(t, build(t, t.Context(), f), "state could not be read", "pg_index", "DROP INDEX IF EXISTS t_idx")
	})
	t.Run("gone", func(t *testing.T) {
		f := &fakeIndexer{states: []fakeState{{false, false}}}
		wantErrContaining(t, build(t, t.Context(), f), "is gone")
	})
}

func TestAsyncWaitContext(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	defer cancel()
	w := asyncWait{Reserve: 30 * time.Second, Max: time.Hour}
	wctx, wcancel := w.waitContext(ctx)
	defer wcancel()
	if got, _ := wctx.Deadline(); !got.Equal(deadline.Add(-30 * time.Second)) {
		t.Errorf("deadline = %s, want the invocation deadline minus the reserve", got)
	}
	wctx2, wcancel2 := w.waitContext(t.Context())
	defer wcancel2()
	if got, ok := wctx2.Deadline(); !ok || time.Until(got) > time.Hour {
		t.Errorf("no invocation deadline: wait deadline = %s, %v; want at most Max", got, ok)
	}
}
