//go:build contract

package app

// Service-level tests on the real database (docs/agents/testing.md
// 「実 DB で service を確かめる」): NoteService wired to the pg repositories and pg.DB as its
// TxRunner, exactly as newServices wires it, on the contract-test database
// (internal/platform/pgtest). make test-contract runs them (with -race).
// Use this form to check a rule that only concurrency on the real store
// can break (the last seat, write skew: docs/agents/transactions.md) through the service method
// itself, instead of copying the service's logic into a repository
// contract test.
//
// Goroutines released together rarely interleave the way that breaks a
// rule, so each test forces the interleaving with a pgtest.Barrier on a
// repository method: every transaction has read before any of them writes.
// Check that such a test can fail: remove the guard (here, the note write
// in NoteService.Index), see the test fail, put the guard back.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgtest"
	"github.com/bankai-tensei/go-keyway/internal/repository/pg"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

// heldNotes holds the first calls of Get at the barrier: Get is the read
// every NoteService transaction here starts with.
type heldNotes struct {
	service.NoteRepository
	b *pgtest.Barrier
}

func (r heldNotes) Get(ctx context.Context, id uuid.UUID) (domain.Note, error) {
	n, err := r.NoteRepository.Get(ctx, id)
	r.b.Wait(ctx)
	return n, err
}

// heldCleanup holds the first call of DeleteNotesCreatedBefore at the
// barrier, after its statements and before its transaction commits.
type heldCleanup struct {
	service.NoteIndexRepository
	b *pgtest.Barrier
}

func (r heldCleanup) DeleteNotesCreatedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	n, err := r.NoteIndexRepository.DeleteNotesCreatedBefore(ctx, cutoff, limit)
	r.b.Wait(ctx)
	return n, err
}

// noteFixture is NoteService on the contract-test database, with the
// repositories it needs and the pg.DB log (to count the 40001 retries).
type noteFixture struct {
	db    *pg.DB
	notes *pg.NoteRepository
	index *pg.NoteIndexRepository
	jobs  *servicetest.Jobs
	logs  *bytes.Buffer // slog's handlers serialize writes
}

func newNoteFixture(t *testing.T) *noteFixture {
	t.Helper()
	pool := pgtest.Pool(t)
	if err := pgtest.ResetTable(t.Context(), pool, "notes"); err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	db := pg.NewDB(pool, slog.New(slog.NewTextHandler(logs, nil)))
	return &noteFixture{db: db, notes: pg.NewNoteRepository(db), index: pg.NewNoteIndexRepository(db), jobs: &servicetest.Jobs{}, logs: logs}
}

// service builds NoteService as newServices does, on the given
// repositories (the fixture's, or barrier wrappers around them).
func (f *noteFixture) service(notes service.NoteRepository, index service.NoteIndexRepository, retention time.Duration) *service.NoteService {
	return service.NewNoteService(notes, f.db, servicetest.NewClock().Now, servicetest.IDs(), f.jobs,
		index, retention, slog.New(slog.DiscardHandler))
}

func (f *noteFixture) retries() int { return strings.Count(f.logs.String(), "resolved by retrying") }

// TestNoteService_ConcurrentUpdates_Postgres: concurrent full replaces of
// one note all succeed (the 40001 of the losers is retried by pg.DB.Run),
// the note ends as exactly one of them (no field mixes two requests),
// CreatedAt survives every retry, and each committed update enqueues its
// job once (retried attempts enqueue nothing). The barrier makes all n
// read the note before any writes it, so n-1 of them do get 40001.
func TestNoteService_ConcurrentUpdates_Postgres(t *testing.T) {
	ctx := t.Context()
	f := newNoteFixture(t)
	created, err := f.service(f.notes, f.index, 0).Create(ctx, service.NoteInput{Title: "title 0", Body: "body 0"})
	if err != nil {
		t.Fatal(err)
	}

	const n = 8 // at most pgtest.MaxConns: each held transaction holds a connection
	b := pgtest.NewBarrier(t, n)
	svc := f.service(heldNotes{f.notes, b}, f.index, 0)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			in := service.NoteInput{Title: fmt.Sprintf("title %d", i+1), Body: fmt.Sprintf("body %d", i+1)}
			_, errs[i] = svc.Update(ctx, created.ID, in)
		})
	}
	wg.Wait()
	if !b.Met() {
		t.Errorf("the barrier timed out: the %d updates did not all read before writing", n)
	}
	for i, err := range errs {
		if err != nil {
			t.Errorf("Update %d = %v, want nil (40001 must be retried, not returned)", i+1, err)
		}
	}
	if got := f.retries(); got != n-1 {
		t.Errorf("transactions resolved by retrying a 40001: %d, want %d (all read, then all wrote one row: every writer but the first conflicts)", got, n-1)
	}

	got, err := svc.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	var k int
	if _, err := fmt.Sscanf(got.Title, "title %d", &k); err != nil || k < 1 || k > n {
		t.Errorf("final Title = %q, want one of the updates", got.Title)
	} else if want := fmt.Sprintf("body %d", k); got.Body != want {
		t.Errorf("final note = %q / %q: Body is not from the same update as Title (want %q)", got.Title, got.Body, want)
	}
	if !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt = %s, want %s (kept by every attempt)", got.CreatedAt, created.CreatedAt)
	}
	if enq := f.jobs.Enqueued(); len(enq) != n+1 {
		t.Errorf("enqueued %d jobs, want %d (one per committed write; a retried attempt enqueues nothing)", len(enq), n+1)
	}
	for _, p := range f.jobs.Enqueued() {
		if j, ok := p.(domain.IndexNoteJob); !ok || j.NoteID != created.ID {
			t.Errorf("enqueued %#v, want IndexNoteJob{NoteID: %s}", p, created.ID)
		}
	}
}

// TestNoteService_IndexVersusCleanup_Postgres: the rule "no index row
// without its note" holds when the index_note job (Index) and the cleanup
// cron (DeleteExpired) handle the same note at once. The barrier holds
// Index after it read the note and cleanup after it deleted the note (not
// yet committed), the interleaving that breaks the rule unless Index also
// writes the note row (its guard, docs/agents/transactions.md 「書き込みスキュー」). With the guard, Index's
// write conflicts with the delete (40001), and its retry finds no note and
// removes the index row. Remove the guard and this test fails with an
// index row left behind.
func TestNoteService_IndexVersusCleanup_Postgres(t *testing.T) {
	ctx := t.Context()
	f := newNoteFixture(t)
	const retention = 24 * time.Hour
	createdAt := domain.NormalizeTime(servicetest.Start.Add(-30 * 24 * time.Hour))
	note := domain.Note{ID: servicetest.ID(1), Title: "expired note", Body: "three words here", CreatedAt: createdAt, UpdatedAt: createdAt}
	if err := f.notes.Create(ctx, note); err != nil {
		t.Fatal(err)
	}
	if err := f.index.DeleteIndex(ctx, note.ID); err != nil { // no index row yet: the job has not run
		t.Fatal(err)
	}

	b := pgtest.NewBarrier(t, 2)
	svc := f.service(heldNotes{f.notes, b}, heldCleanup{f.index, b}, retention)
	var indexErr, cleanupErr error
	var wg sync.WaitGroup
	wg.Go(func() { indexErr = svc.Index(ctx, note.ID) })
	wg.Go(func() { cleanupErr = svc.DeleteExpired(ctx, createdAt.Add(2*retention)) })
	wg.Wait()
	if !b.Met() {
		t.Errorf("the barrier timed out: Index and cleanup did not both reach it")
	}
	if indexErr != nil || cleanupErr != nil {
		t.Fatalf("Index = %v, DeleteExpired = %v; want nil, nil", indexErr, cleanupErr)
	}

	if _, err := f.notes.Get(ctx, note.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Get(note) = %v, want domain.ErrNotFound (cleanup deleted it)", err)
	}
	if words, _, err := f.index.GetIndex(ctx, note.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("GetIndex(note) = %d words, %v; want domain.ErrNotFound: an index row outlived its note (did Index stop writing the note row? docs/agents/transactions.md 「書き込みスキュー」)", words, err)
	}
	if got := f.retries(); got != 1 {
		t.Errorf("transactions resolved by retrying a 40001: %d, want 1 (the later writer of the note row)", got)
	}
}
