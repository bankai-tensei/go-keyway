package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// NoteRepository stores domain.Note. Implementations satisfy it
// structurally and pass contracttest.RunCRUD (see docs/agents/testing.md 「repository の契約」).
type NoteRepository interface {
	Create(ctx context.Context, item domain.Note) error
	Get(ctx context.Context, id uuid.UUID) (domain.Note, error)
	List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Note], error)
	Update(ctx context.Context, item domain.Note) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// NoteInput is the client-writable part of a domain.Note, used by Create
// and Update (a full replace).
type NoteInput struct {
	Title       string
	Body        string
	PublishedAt *time.Time
}

// note builds the entity to store from in. Every time is normalized here.
func (in NoteInput) note(id uuid.UUID, createdAt, updatedAt time.Time) domain.Note {
	return domain.Note{
		ID:          id,
		Title:       in.Title,
		Body:        in.Body,
		PublishedAt: domain.NormalizeTimePtr(in.PublishedAt),
		CreatedAt:   domain.NormalizeTime(createdAt),
		UpdatedAt:   domain.NormalizeTime(updatedAt),
	}
}

// validate checks the input rules the OpenAPI schema cannot express and
// returns domain.InvalidArgument with every problem (field names are JSON
// pointers, like the request validator's). Add business rules here.
func (in NoteInput) validate() error {
	var errs []domain.FieldError
	errs = append(errs, domain.CheckTimePtr("/published_at", in.PublishedAt)...)
	if len(errs) > 0 {
		return domain.InvalidArgument(errs...)
	}
	return nil
}

// NoteService is the business logic of notes.
type NoteService struct {
	repo  NoteRepository
	tx    TxRunner
	clock Clock
	newID IDGenerator
	// Beyond the generated CRUD: the index_note job (note_index.go) and
	// the cleanup cron (note_cleanup.go).
	jobs      JobEnqueuer
	index     NoteIndexRepository
	retention time.Duration
	log       *slog.Logger
}

// NewNoteService returns a NoteService. Production code passes Now and
// NewID; tests pass a fixed clock and deterministic IDs. jobs, index,
// retention (NOTES_RETENTION; 0 keeps notes forever) and log serve the
// index_note job (note_index.go) and the cleanup cron (note_cleanup.go).
func NewNoteService(repo NoteRepository, tx TxRunner, clock Clock, newID IDGenerator, jobs JobEnqueuer, index NoteIndexRepository, retention time.Duration, log *slog.Logger) *NoteService {
	return &NoteService{repo: repo, tx: tx, clock: clock, newID: newID, jobs: jobs, index: index, retention: retention, log: log}
}

// Create stores a new note with a fresh ID and CreatedAt = UpdatedAt = now.
// The write runs in a transaction like Update's: add writes that must
// commit with it inside Run, side effects (Enqueue) after Run returns.
func (s *NoteService) Create(ctx context.Context, in NoteInput) (domain.Note, error) {
	if err := in.validate(); err != nil {
		return domain.Note{}, err
	}
	id, err := s.newID()
	if err != nil {
		return domain.Note{}, err
	}
	now := s.clock()
	item := in.note(id, now, now)
	if err := s.tx.Run(ctx, func(ctx context.Context) error {
		return s.repo.Create(ctx, item)
	}); err != nil {
		return domain.Note{}, err
	}
	s.enqueueIndex(ctx, item.ID)
	return item, nil
}

// Get returns the note with the given ID, or domain.ErrNotFound.
func (s *NoteService) Get(ctx context.Context, id uuid.UUID) (domain.Note, error) {
	return s.repo.Get(ctx, id)
}

// List returns one page of notes, newest first. p.Limit 0 means
// domain.DefaultLimit.
func (s *NoteService) List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Note], error) {
	p, err := listParams(p)
	if err != nil {
		return domain.Page[domain.Note]{}, err
	}
	return s.repo.List(ctx, p)
}

// Update replaces every client-writable field of an existing note, keeps
// its CreatedAt and sets UpdatedAt = now. A missing ID is domain.ErrNotFound.
func (s *NoteService) Update(ctx context.Context, id uuid.UUID, in NoteInput) (domain.Note, error) {
	if err := in.validate(); err != nil {
		return domain.Note{}, err
	}
	now := s.clock()
	var item domain.Note
	err := s.tx.Run(ctx, func(ctx context.Context) error {
		cur, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		item = in.note(id, cur.CreatedAt, now)
		return s.repo.Update(ctx, item)
	})
	if err != nil {
		return domain.Note{}, err
	}
	s.enqueueIndex(ctx, id)
	return item, nil
}

// Delete removes the note with the given ID, or returns domain.ErrNotFound.
func (s *NoteService) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.Delete(ctx, id); err != nil {
		return err
	}
	s.enqueueIndex(ctx, id)
	return nil
}
