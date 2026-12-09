//go:build contract

package pg

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// resetNoteIndex empties note_index (keyed by note_id, so not resetTable).
func resetNoteIndex(t *testing.T) {
	t.Helper()
	for {
		tag, err := testPool.Exec(t.Context(), `DELETE FROM note_index WHERE note_id IN (SELECT note_id FROM note_index LIMIT 1000)`)
		if err != nil {
			t.Fatal(err)
		}
		if tag.RowsAffected() == 0 {
			return
		}
	}
}

func TestNoteIndexRepository(t *testing.T) {
	resetNoteIndex(t)
	r := NewNoteIndexRepository(testDB)
	ctx := t.Context()
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("note index contract"))
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)

	if _, _, err := r.GetIndex(ctx, id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetIndex of a missing row = %v, want ErrNotFound", err)
	}
	// Put is an upsert: twice, then with new values.
	for i, put := range []struct {
		words int64
		at    time.Time
	}{{3, t0}, {3, t0}, {7, t0.Add(time.Minute)}} {
		if err := r.PutIndex(ctx, id, put.words, put.at); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
		words, at, err := r.GetIndex(ctx, id)
		if err != nil || words != put.words || !at.Equal(put.at) {
			t.Fatalf("after put %d: %d, %v, %v; want %d, %v", i, words, at, err, put.words, put.at)
		}
	}
	// Delete is idempotent.
	for i := range 2 {
		if err := r.DeleteIndex(ctx, id); err != nil {
			t.Fatalf("delete %d: %v", i, err)
		}
	}
	if _, _, err := r.GetIndex(ctx, id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetIndex after delete = %v, want ErrNotFound", err)
	}
}

// cleanupFixture fills notes with notes created at base + i minutes for i in
// [-before, after) and gives every note an index row. It returns the IDs of
// the notes created before base.
func cleanupFixture(t *testing.T, base time.Time, before, after int) []uuid.UUID {
	t.Helper()
	ctx := t.Context()
	if err := resetTable("notes")(ctx); err != nil {
		t.Fatal(err)
	}
	resetNoteIndex(t)
	notes, index := NewNoteRepository(testDB), NewNoteIndexRepository(testDB)
	var expired []uuid.UUID
	for i := -before; i < after; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		id := uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "cleanup %d", i))
		n := domain.Note{ID: id, Title: "t", Body: "b", CreatedAt: at, UpdatedAt: at}
		if err := notes.Create(ctx, n); err != nil {
			t.Fatal(err)
		}
		if err := index.PutIndex(ctx, id, 2, at); err != nil {
			t.Fatal(err)
		}
		if i < 0 {
			expired = append(expired, id)
		}
	}
	return expired
}

// countRows returns the number of rows of notes and of note_index.
func countRows(t *testing.T) (notes, index int64) {
	t.Helper()
	if err := testPool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM notes), (SELECT count(*) FROM note_index)`).Scan(&notes, &index); err != nil {
		t.Fatal(err)
	}
	return notes, index
}

// deleteBatch runs one cleanup batch the way the service does: one
// transaction.
func deleteBatch(t *testing.T, cutoff time.Time, limit int) int64 {
	t.Helper()
	r := NewNoteIndexRepository(testDB)
	var n int64
	err := testDB.Run(t.Context(), func(ctx context.Context) error {
		var err error
		n, err = r.DeleteNotesCreatedBefore(ctx, cutoff, limit)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestDeleteNotesCreatedBefore: at most limit notes per call, oldest first,
// only notes created strictly before the cut-off, with their index rows;
// once nothing is left a call deletes nothing (running twice is harmless).
func TestDeleteNotesCreatedBefore(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	expired := cleanupFixture(t, base, 7, 3) // 7 expired, 3 at or after base
	ctx := t.Context()
	notes := NewNoteRepository(testDB)

	if n := deleteBatch(t, base, 4); n != 4 {
		t.Fatalf("first batch deleted %d, want 4", n)
	}
	// Oldest first: the 4 oldest are gone (with their index rows), the rest are not.
	idx := NewNoteIndexRepository(testDB)
	for i, id := range expired {
		_, errNote := notes.Get(ctx, id)
		_, _, errIdx := idx.GetIndex(ctx, id)
		gone := errors.Is(errNote, domain.ErrNotFound) && errors.Is(errIdx, domain.ErrNotFound)
		if gone != (i < 4) {
			t.Errorf("expired note %d: note %v, index %v", i, errNote, errIdx)
		}
	}
	if n := deleteBatch(t, base, 4); n != 3 {
		t.Fatalf("second batch deleted %d, want 3", n)
	}
	for range 2 {
		if n := deleteBatch(t, base, 4); n != 0 {
			t.Fatalf("batch after the end deleted %d, want 0", n)
		}
	}
	// The note created exactly at the cut-off and the later ones remain, indexed.
	if notesLeft, indexLeft := countRows(t); notesLeft != 3 || indexLeft != 3 {
		t.Fatalf("left %d notes, %d index rows; want 3 and 3", notesLeft, indexLeft)
	}
	if _, err := notes.Get(ctx, uuid.NewSHA1(uuid.NameSpaceOID, []byte("cleanup 0"))); err != nil {
		t.Fatalf("note created exactly at the cut-off: %v", err)
	}
}

// TestDeleteNotesCreatedBeforeConcurrently: several cleanups running at
// once (overlapping cron runs) all succeed (conflicts are retried by Run)
// and delete every expired note exactly once, nothing else.
func TestDeleteNotesCreatedBeforeConcurrently(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const expired, kept, workers, limit = 120, 5, 4, 10
	cleanupFixture(t, base, expired, kept)
	r := NewNoteIndexRepository(testDB)
	var total atomic.Int64
	errs := make(chan error, workers)
	for range workers {
		go func() {
			ctx := context.WithoutCancel(t.Context())
			for {
				var n int64
				err := testDB.Run(ctx, func(ctx context.Context) error {
					var err error
					n, err = r.DeleteNotesCreatedBefore(ctx, base, limit)
					return err
				})
				if err != nil || n == 0 {
					errs <- err
					return
				}
				total.Add(n)
			}
		}()
	}
	for range workers {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if total.Load() != expired {
		t.Errorf("deleted %d notes in total, want %d", total.Load(), expired)
	}
	if notesLeft, indexLeft := countRows(t); notesLeft != kept || indexLeft != kept {
		t.Fatalf("left %d notes, %d index rows; want %d and %d", notesLeft, indexLeft, kept, kept)
	}
}

// TestNoteIndexRepositoryConcurrentPut: duplicate deliveries of index_note
// may run at the same time; concurrent upserts of one row must all succeed
// (40001 is retried by DB.do) and leave one of the written values.
func TestNoteIndexRepositoryConcurrentPut(t *testing.T) {
	resetNoteIndex(t)
	r := NewNoteIndexRepository(testDB)
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("note index concurrent"))
	const n = 8
	errs := make(chan error, n)
	for i := range n {
		go func() {
			errs <- r.PutIndex(context.WithoutCancel(t.Context()), id, int64(i), time.Unix(int64(i), 0).UTC())
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	words, at, err := r.GetIndex(t.Context(), id)
	if err != nil || !at.Equal(time.Unix(words, 0).UTC()) {
		t.Fatalf("row = %d, %v, %v; want one consistent write", words, at, err)
	}
}
