package pg

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	pggen "github.com/bankai-tensei/go-keyway/internal/gen/pg"
)

// NoteIndexRepository stores the derived data of notes in the note_index
// table (db/migrations/*_create_note_index.up.sql, queries in
// db/queries/note_index.sql), one row per note. It is not a CRUD resource:
// the index_note job writes it (service.NoteService.Index), nothing serves it
// over HTTP.
type NoteIndexRepository struct {
	db *DB
}

// NewNoteIndexRepository returns the Postgres repository for note_index.
func NewNoteIndexRepository(db *DB) *NoteIndexRepository {
	return &NoteIndexRepository{db: db}
}

// PutIndex creates or replaces the index row of note noteID (an upsert, so
// running it twice is the same as once).
func (r *NoteIndexRepository) PutIndex(ctx context.Context, noteID uuid.UUID, wordCount int64, indexedAt time.Time) error {
	return r.db.do(ctx, "note_index.put", func(q Querier) error {
		return pggen.New(q).PutNoteIndex(ctx, pggen.PutNoteIndexParams{NoteID: noteID, WordCount: wordCount, IndexedAt: indexedAt})
	})
}

// DeleteIndex removes the index row of note noteID. A missing row is not an
// error (the job that removes it may run twice).
func (r *NoteIndexRepository) DeleteIndex(ctx context.Context, noteID uuid.UUID) error {
	return r.db.do(ctx, "note_index.delete", func(q Querier) error {
		return pggen.New(q).DeleteNoteIndex(ctx, noteID)
	})
}

// DeleteNotesCreatedBefore deletes up to limit notes with CreatedAt before
// cutoff (strictly), oldest first, together with their index rows, and
// returns how many notes it deleted. Call it inside TxRunner.Run so the
// two statements form one transaction (one batch); the caller keeps the
// batch within Aurora DSQL's 3,000 rows per transaction (limit notes + at
// most limit index rows).
func (r *NoteIndexRepository) DeleteNotesCreatedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	var deleted int64
	err := r.db.do(ctx, "note_index.delete_notes_created_before", func(q Querier) error {
		arg := pggen.DeleteNotesCreatedBeforeParams{Cutoff: cutoff, BatchSize: int32(limit)}
		if _, err := pggen.New(q).DeleteNoteIndexOfNotesCreatedBefore(ctx, pggen.DeleteNoteIndexOfNotesCreatedBeforeParams(arg)); err != nil {
			return err
		}
		var err error
		deleted, err = pggen.New(q).DeleteNotesCreatedBefore(ctx, arg)
		return err
	})
	return deleted, err
}

// GetIndex returns the word count and indexing time of note noteID, or
// domain.ErrNotFound. The service does not need it (nothing reads the index
// yet); the contract tests do.
func (r *NoteIndexRepository) GetIndex(ctx context.Context, noteID uuid.UUID) (wordCount int64, indexedAt time.Time, err error) {
	var row pggen.NoteIndex
	err = r.db.do(ctx, "note_index.get", func(q Querier) error {
		var err error
		row, err = pggen.New(q).GetNoteIndex(ctx, noteID)
		return err
	})
	if err != nil {
		return 0, time.Time{}, err
	}
	return row.WordCount, domain.NormalizeTime(row.IndexedAt), nil
}
