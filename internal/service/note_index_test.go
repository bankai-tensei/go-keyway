package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

// errRetry stands for SQLSTATE 40001: retryTx runs the function again.
var errRetry = errors.New("serialization failure (test)")

// retryTx is a TxRunner that, like pg.DB.Run, runs fn again while it fails
// with errRetry, and records whether a Run is in progress.
type retryTx struct {
	inRun    bool
	attempts int
}

func (x *retryTx) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	x.inRun = true
	defer func() { x.inRun = false }()
	for {
		x.attempts++
		if err := fn(ctx); !errors.Is(err, errRetry) {
			return err
		}
	}
}

// orderedJobs is a JobEnqueuer that fails the test when called while tx is
// inside Run (enqueue-after-commit rule) and records the payloads.
type orderedJobs struct {
	t        *testing.T
	tx       *retryTx
	err      error
	enqueued []domain.JobPayload
}

func (j *orderedJobs) Enqueue(_ context.Context, p domain.JobPayload) error {
	if j.tx.inRun {
		j.t.Errorf("Enqueue(%#v) called inside TxRunner.Run", p)
	}
	j.enqueued = append(j.enqueued, p)
	return j.err
}

// flakyNotes fails the first failCreates Creates with errRetry (before
// storing anything, as a rolled-back attempt leaves nothing), and every
// Create with createErr if set.
type flakyNotes struct {
	service.NoteRepository
	failCreates int
	createErr   error
}

func (f *flakyNotes) Create(ctx context.Context, n domain.Note) error {
	if f.createErr != nil {
		return f.createErr
	}
	if f.failCreates > 0 {
		f.failCreates--
		return errRetry
	}
	return f.NoteRepository.Create(ctx, n)
}

type indexFixture struct {
	svc   *service.NoteService
	notes *flakyNotes
	tx    *retryTx
	jobs  *orderedJobs
	index *servicetest.NoteIndex
	clock *servicetest.Clock
	logs  *bytes.Buffer
}

func newIndexFixture(t *testing.T) *indexFixture {
	f := &indexFixture{
		notes: &flakyNotes{NoteRepository: memory.New(func(x domain.Note) uuid.UUID { return x.ID })},
		tx:    &retryTx{},
		index: servicetest.NewNoteIndex(),
		clock: servicetest.NewClock(),
		logs:  &bytes.Buffer{},
	}
	f.jobs = &orderedJobs{t: t, tx: f.tx}
	log := slog.New(slog.NewJSONHandler(f.logs, nil))
	f.svc = service.NewNoteService(f.notes, f.tx, f.clock.Now, servicetest.IDs(), f.jobs, f.index, 0, log)
	return f
}

func (f *indexFixture) wantEnqueued(t *testing.T, ids ...uuid.UUID) {
	t.Helper()
	var want []domain.JobPayload
	for _, id := range ids {
		want = append(want, domain.IndexNoteJob{NoteID: id})
	}
	if len(f.jobs.enqueued) != len(want) {
		t.Fatalf("enqueued %v, want %v", f.jobs.enqueued, want)
	}
	for i := range want {
		if f.jobs.enqueued[i] != want[i] {
			t.Fatalf("enqueued %v, want %v", f.jobs.enqueued, want)
		}
	}
}

func TestNoteService_CreateEnqueuesIndexAfterCommit(t *testing.T) {
	f := newIndexFixture(t)
	n, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != servicetest.ID(1) || f.tx.attempts != 1 {
		t.Fatalf("created %s in %d attempts", n.ID, f.tx.attempts)
	}
	f.wantEnqueued(t, n.ID) // and orderedJobs checked it ran after Run
}

func TestNoteService_CreateRetriedTransactionEnqueuesOnce(t *testing.T) {
	f := newIndexFixture(t)
	f.notes.failCreates = 2
	n, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if f.tx.attempts != 3 {
		t.Fatalf("transaction attempts = %d, want 3", f.tx.attempts)
	}
	f.wantEnqueued(t, n.ID)
}

func TestNoteService_FailedCreateEnqueuesNothing(t *testing.T) {
	f := newIndexFixture(t)
	f.notes.createErr = domain.ErrConflict
	_, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	wantErr(t, err, domain.ErrConflict)
	f.wantEnqueued(t)
}

// TestNoteService_EnqueueFailureIsLoggedNotReturned pins the chosen
// behaviour (docs/decisions/0003-enqueue-after-commit.md): the note is
// committed, so Create succeeds; the failure is an ERROR log naming the job
// and the note.
func TestNoteService_EnqueueFailureIsLoggedNotReturned(t *testing.T) {
	f := newIndexFixture(t)
	f.jobs.err = errors.New("sqs unavailable")
	n, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatalf("Create = %v; a committed note must not be reported as failed", err)
	}
	if _, err := f.svc.Get(t.Context(), n.ID); err != nil {
		t.Fatalf("note not stored: %v", err)
	}
	var rec struct {
		Level  string `json:"level"`
		Job    string `json:"job"`
		NoteID string `json:"note_id"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(f.logs.Bytes(), &rec); err != nil {
		t.Fatalf("want exactly one JSON log record: %v\n%s", err, f.logs)
	}
	if rec.Level != "ERROR" || rec.Job != "index_note" || rec.NoteID != n.ID.String() || !strings.Contains(rec.Error, "sqs unavailable") {
		t.Errorf("log record = %+v", rec)
	}
}

func TestNoteService_UpdateAndDeleteEnqueueIndex(t *testing.T) {
	f := newIndexFixture(t)
	n, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(t.Context(), n.ID, servicetest.NoteInput(2)); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	// Failed writes enqueue nothing.
	_, err = f.svc.Update(t.Context(), n.ID, servicetest.NoteInput(3))
	wantErr(t, err, domain.ErrNotFound)
	wantErr(t, f.svc.Delete(t.Context(), n.ID), domain.ErrNotFound)
	f.wantEnqueued(t, n.ID, n.ID, n.ID)
}

func TestNoteService_Index(t *testing.T) {
	f := newIndexFixture(t)
	n, err := f.svc.Create(t.Context(), service.NoteInput{Title: "Hello  world", Body: " one two\nthree "})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	want := servicetest.NoteIndexRow{WordCount: 5, IndexedAt: domain.NormalizeTime(f.clock.Now())}

	// Idempotent: a duplicate delivery leaves the same row.
	for range 2 {
		if err := f.svc.Index(t.Context(), n.ID); err != nil {
			t.Fatal(err)
		}
		if got, ok := f.index.Row(n.ID); !ok || got != want {
			t.Fatalf("index row = %+v, %v; want %+v", got, ok, want)
		}
	}
	if !strings.Contains(f.logs.String(), `"msg":"note indexed"`) {
		t.Errorf("no log line:\n%s", f.logs)
	}
	// The guard writes the note back as read: nothing about it changes.
	if got, err := f.svc.Get(t.Context(), n.ID); err != nil || got != n {
		t.Errorf("note after Index = %+v, %v; want it unchanged: %+v", got, err, n)
	}

	// Late or out-of-order message: the job reads the current note, so an
	// old message after an update still yields the current word count.
	if _, err := f.svc.Update(t.Context(), n.ID, service.NoteInput{Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Index(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.index.Row(n.ID); got.WordCount != 2 {
		t.Fatalf("word count after update = %d, want 2", got.WordCount)
	}
}

func TestNoteService_IndexMissingNote(t *testing.T) {
	f := newIndexFixture(t)
	n, err := f.svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Index(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(t.Context(), n.ID); err != nil {
		t.Fatal(err)
	}
	// The note is gone: its row is removed, twice is fine, and a note that
	// never existed is not an error either (no retry, no DLQ).
	for _, id := range []uuid.UUID{n.ID, n.ID, servicetest.ID(99)} {
		if err := f.svc.Index(t.Context(), id); err != nil {
			t.Fatalf("Index(%s) = %v, want nil", id, err)
		}
	}
	if f.index.Len() != 0 {
		t.Fatalf("%d index rows left, want 0", f.index.Len())
	}
}
