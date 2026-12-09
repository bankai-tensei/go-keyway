package servicetest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
)

// NoteIndexRow is one row of NoteIndex.
type NoteIndexRow struct {
	WordCount int64
	IndexedAt time.Time
}

// NoteIndex is an in-memory service.NoteIndexRepository. Safe for
// concurrent use.
type NoteIndex struct {
	// DeleteNotes implements DeleteNotesCreatedBefore (cleanup tests set
	// it); nil makes DeleteNotesCreatedBefore fail.
	DeleteNotes func(ctx context.Context, cutoff time.Time, limit int) (int64, error)

	mu   sync.Mutex
	rows map[uuid.UUID]NoteIndexRow
	puts int
}

// NewNoteIndex returns an empty NoteIndex.
func NewNoteIndex() *NoteIndex {
	return &NoteIndex{rows: map[uuid.UUID]NoteIndexRow{}}
}

// PutIndex creates or replaces the row of noteID.
func (x *NoteIndex) PutIndex(_ context.Context, noteID uuid.UUID, wordCount int64, indexedAt time.Time) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.rows[noteID] = NoteIndexRow{WordCount: wordCount, IndexedAt: indexedAt}
	x.puts++
	return nil
}

// DeleteIndex removes the row of noteID, if any.
func (x *NoteIndex) DeleteIndex(_ context.Context, noteID uuid.UUID) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.rows, noteID)
	return nil
}

// DeleteNotesCreatedBefore calls x.DeleteNotes.
func (x *NoteIndex) DeleteNotesCreatedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if x.DeleteNotes == nil {
		return 0, errors.New("servicetest.NoteIndex: DeleteNotes is not set")
	}
	return x.DeleteNotes(ctx, cutoff, limit)
}

// Row returns the row of noteID and whether it exists.
func (x *NoteIndex) Row(noteID uuid.UUID) (NoteIndexRow, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	r, ok := x.rows[noteID]
	return r, ok
}

// Len returns the number of rows.
func (x *NoteIndex) Len() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return len(x.rows)
}

// Puts returns how many times PutIndex was called.
func (x *NoteIndex) Puts() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.puts
}
