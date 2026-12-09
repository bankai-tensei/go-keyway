package service_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

const testRetention = 30 * 24 * time.Hour

// cleanupFixture runs DeleteExpired against a fake store of note creation
// times that applies the repository's predicate (created_at < cutoff,
// oldest first, at most limit) and records every batch.
type cleanupFixture struct {
	svc     *service.NoteService
	tx      *retryTx
	clock   *servicetest.Clock
	logs    *bytes.Buffer
	created []time.Time // remaining notes, by creation time
	cutoffs []time.Time // cutoff of each batch
	limits  []int
	perCall time.Duration // the clock advances this much per batch
	failAt  int           // batch number (1-based) that fails; 0: none
	retry   bool          // the first attempt of every batch hits errRetry
}

func newCleanupFixture(t *testing.T, retention time.Duration) *cleanupFixture {
	f := &cleanupFixture{tx: &retryTx{}, clock: servicetest.NewClock(), logs: &bytes.Buffer{}}
	index := servicetest.NewNoteIndex()
	attempt := 0
	index.DeleteNotes = func(_ context.Context, cutoff time.Time, limit int) (int64, error) {
		if !f.tx.inRun {
			t.Error("DeleteNotesCreatedBefore called outside TxRunner.Run")
		}
		attempt++
		if f.retry && attempt%2 == 1 {
			return 0, errRetry
		}
		f.cutoffs = append(f.cutoffs, cutoff)
		f.limits = append(f.limits, limit)
		if len(f.cutoffs) == f.failAt {
			return 0, errors.New("connection reset")
		}
		f.clock.Advance(f.perCall)
		slices.SortFunc(f.created, func(a, b time.Time) int { return a.Compare(b) })
		var n int64
		for len(f.created) > 0 && f.created[0].Before(cutoff) && n < int64(limit) {
			f.created = f.created[1:]
			n++
		}
		return n, nil
	}
	notes := memory.New(func(x domain.Note) uuid.UUID { return x.ID })
	log := slog.New(slog.NewJSONHandler(f.logs, nil))
	f.svc = service.NewNoteService(notes, f.tx, f.clock.Now, servicetest.IDs(), &servicetest.Jobs{}, index, retention, log)
	return f
}

// add adds n notes created at t.
func (f *cleanupFixture) add(n int, t time.Time) {
	for range n {
		f.created = append(f.created, t)
	}
}

func (f *cleanupFixture) wantLog(t *testing.T, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(f.logs.String(), p) {
			t.Errorf("log lacks %s:\n%s", p, f.logs)
		}
	}
}

func TestNoteService_DeleteExpiredBatches(t *testing.T) {
	f := newCleanupFixture(t, testRetention)
	scheduled := servicetest.Start
	f.add(2*service.NoteCleanupBatchSize+234, scheduled.Add(-testRetention-time.Hour))
	f.add(5, scheduled.Add(-time.Hour))
	if err := f.svc.DeleteExpired(t.Context(), scheduled); err != nil {
		t.Fatal(err)
	}
	if len(f.created) != 5 || len(f.cutoffs) != 3 {
		t.Fatalf("%d notes left (want 5) after %d batches (want 3)", len(f.created), len(f.cutoffs))
	}
	for _, l := range f.limits {
		if l != service.NoteCleanupBatchSize || l > 1000 {
			t.Fatalf("batch limit %d, want %d (at most 1,000 rows with index rows)", l, service.NoteCleanupBatchSize)
		}
	}
	f.wantLog(t, `"msg":"notes cleanup done"`, `"deleted":1234`, `"batches":3`, `"work_remains":false`)
}

func TestNoteService_DeleteExpiredStopsAtTimeBudget(t *testing.T) {
	f := newCleanupFixture(t, testRetention)
	f.perCall = service.NoteCleanupBudget / 2
	scheduled := servicetest.Start
	f.add(10*service.NoteCleanupBatchSize, scheduled.Add(-testRetention-time.Hour))

	if err := f.svc.DeleteExpired(t.Context(), scheduled); err != nil {
		t.Fatalf("a run that used up its budget must succeed: %v", err)
	}
	if len(f.cutoffs) != 2 || len(f.created) != 8*service.NoteCleanupBatchSize {
		t.Fatalf("%d batches, %d left; want 2 batches (budget), %d left", len(f.cutoffs), len(f.created), 8*service.NoteCleanupBatchSize)
	}
	f.wantLog(t, `"level":"WARN"`, `"deleted":1000`, `"batches":2`, `"work_remains":true`)

	// The next run continues where this one stopped.
	f.logs.Reset()
	f.perCall = 0
	if err := f.svc.DeleteExpired(t.Context(), scheduled.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(f.created) != 0 {
		t.Fatalf("%d notes left after the second run", len(f.created))
	}
	f.wantLog(t, `"deleted":4000`, `"work_remains":false`)
}

// TestNoteService_DeleteExpiredRetentionBoundary: the cut-off is exactly
// ScheduledTime − retention (normalized), not the clock; a note created
// exactly at the cut-off is kept, one a microsecond older is deleted.
func TestNoteService_DeleteExpiredRetentionBoundary(t *testing.T) {
	f := newCleanupFixture(t, testRetention)
	f.clock.Advance(7 * time.Hour) // the run is late: the clock must not matter
	scheduled := servicetest.Start
	cutoff := domain.NormalizeTime(scheduled.Add(-testRetention))
	f.add(1, cutoff.Add(-time.Microsecond))
	f.add(1, cutoff)
	f.add(1, cutoff.Add(time.Microsecond))
	if err := f.svc.DeleteExpired(t.Context(), scheduled); err != nil {
		t.Fatal(err)
	}
	if len(f.cutoffs) != 1 || !f.cutoffs[0].Equal(cutoff) || f.cutoffs[0].Location() != time.UTC {
		t.Fatalf("cutoffs %v, want [%v] in UTC", f.cutoffs, cutoff)
	}
	if !slices.Equal(f.created, []time.Time{cutoff, cutoff.Add(time.Microsecond)}) {
		t.Fatalf("left %v, want the notes at and after the cut-off", f.created)
	}
}

func TestNoteService_DeleteExpiredDisabled(t *testing.T) {
	f := newCleanupFixture(t, 0)
	f.add(3, servicetest.Start.AddDate(-10, 0, 0))
	if err := f.svc.DeleteExpired(t.Context(), servicetest.Start); err != nil {
		t.Fatal(err)
	}
	if len(f.cutoffs) != 0 || len(f.created) != 3 {
		t.Fatalf("retention 0 deleted notes (%d batches)", len(f.cutoffs))
	}
	f.wantLog(t, "NOTES_RETENTION is 0")
}

func TestNoteService_DeleteExpiredRetriesAndFailures(t *testing.T) {
	// A batch whose transaction is retried (40001) counts once.
	f := newCleanupFixture(t, testRetention)
	f.retry = true
	f.add(service.NoteCleanupBatchSize+1, servicetest.Start.Add(-testRetention-time.Hour))
	if err := f.svc.DeleteExpired(t.Context(), servicetest.Start); err != nil {
		t.Fatal(err)
	}
	f.wantLog(t, `"deleted":501`, `"batches":2`)

	// A failing batch fails the run (Scheduler retries it) and says how far it got.
	f = newCleanupFixture(t, testRetention)
	f.failAt = 2
	f.add(3*service.NoteCleanupBatchSize, servicetest.Start.Add(-testRetention-time.Hour))
	err := f.svc.DeleteExpired(t.Context(), servicetest.Start)
	if err == nil || !strings.Contains(err.Error(), "batch 2 (after deleting 500 notes") || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("error = %v", err)
	}
}
