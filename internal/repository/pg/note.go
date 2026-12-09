package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	pggen "github.com/bankai-tensei/go-keyway/internal/gen/pg"
)

// NoteRepository stores domain.Note in the notes table
// (db/migrations/*_create_notes.up.sql, queries in db/queries/notes.sql).
type NoteRepository struct {
	db *DB
}

// NewNoteRepository returns the Postgres repository for notes.
func NewNoteRepository(db *DB) *NoteRepository {
	return &NoteRepository{db: db}
}

// Create inserts x; an existing ID → domain.ErrConflict.
func (r *NoteRepository) Create(ctx context.Context, x domain.Note) error {
	return r.db.do(ctx, "notes.create", func(q Querier) error {
		return pggen.New(q).CreateNote(ctx, pggen.CreateNoteParams{
			ID:          x.ID,
			Title:       x.Title,
			Body:        x.Body,
			PublishedAt: x.PublishedAt,
			CreatedAt:   x.CreatedAt,
			UpdatedAt:   x.UpdatedAt,
		})
	})
}

// Get returns the note with the given ID, or domain.ErrNotFound.
func (r *NoteRepository) Get(ctx context.Context, id uuid.UUID) (domain.Note, error) {
	var row pggen.Note
	err := r.db.do(ctx, "notes.get", func(q Querier) error {
		var err error
		row, err = pggen.New(q).GetNote(ctx, id)
		return err
	})
	if err != nil {
		return domain.Note{}, err
	}
	return noteFromRow(row), nil
}

// List returns one page of notes in descending ID order.
func (r *NoteRepository) List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Note], error) {
	after, hasCursor, err := p.After()
	if err != nil {
		return domain.Page[domain.Note]{}, fmt.Errorf("pg: notes.list: %w", err)
	}
	pageSize := int32(p.Limit + 1) // one extra row tells NewPage whether more follow
	var rows []pggen.Note
	err = r.db.do(ctx, "notes.list", func(q Querier) error {
		var err error
		if hasCursor {
			rows, err = pggen.New(q).ListNotesAfter(ctx, pggen.ListNotesAfterParams{After: after, PageSize: pageSize})
		} else {
			rows, err = pggen.New(q).ListNotes(ctx, pageSize)
		}
		return err
	})
	if err != nil {
		return domain.Page[domain.Note]{}, err
	}
	items := make([]domain.Note, len(rows))
	for i, row := range rows {
		items[i] = noteFromRow(row)
	}
	return domain.NewPage(items, p.Limit, func(x domain.Note) uuid.UUID { return x.ID }), nil
}

// Update replaces every field of an existing note, or returns
// domain.ErrNotFound.
func (r *NoteRepository) Update(ctx context.Context, x domain.Note) error {
	return r.db.doAffecting(ctx, "notes.update", func(q Querier) (int64, error) {
		return pggen.New(q).UpdateNote(ctx, pggen.UpdateNoteParams{
			ID:          x.ID,
			Title:       x.Title,
			Body:        x.Body,
			PublishedAt: x.PublishedAt,
			CreatedAt:   x.CreatedAt,
			UpdatedAt:   x.UpdatedAt,
		})
	})
}

// Delete removes the note with the given ID, or returns domain.ErrNotFound.
func (r *NoteRepository) Delete(ctx context.Context, id uuid.UUID) error {
	return r.db.doAffecting(ctx, "notes.delete", func(q Querier) (int64, error) {
		return pggen.New(q).DeleteNote(ctx, id)
	})
}

// noteFromRow converts a sqlc row to the domain entity, with times in UTC.
func noteFromRow(row pggen.Note) domain.Note {
	return domain.Note{
		ID:          row.ID,
		Title:       row.Title,
		Body:        row.Body,
		PublishedAt: domain.NormalizeTimePtr(row.PublishedAt),
		CreatedAt:   domain.NormalizeTime(row.CreatedAt),
		UpdatedAt:   domain.NormalizeTime(row.UpdatedAt),
	}
}
