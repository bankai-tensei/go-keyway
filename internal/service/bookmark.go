package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// BookmarkRepository stores domain.Bookmark. Implementations satisfy it
// structurally and pass contracttest.RunCRUD (see docs/agents/testing.md 「repository の契約」).
type BookmarkRepository interface {
	Create(ctx context.Context, item domain.Bookmark) error
	Get(ctx context.Context, id uuid.UUID) (domain.Bookmark, error)
	List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Bookmark], error)
	Update(ctx context.Context, item domain.Bookmark) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// BookmarkInput is the client-writable part of a domain.Bookmark, used by Create
// and Update (a full replace).
type BookmarkInput struct {
	URL      string
	Title    string
	Archived bool
	ReadAt   *time.Time
}

// bookmark builds the entity to store from in. Every time is normalized here.
func (in BookmarkInput) bookmark(id uuid.UUID, createdAt, updatedAt time.Time) domain.Bookmark {
	return domain.Bookmark{
		ID:        id,
		URL:       in.URL,
		Title:     in.Title,
		Archived:  in.Archived,
		ReadAt:    domain.NormalizeTimePtr(in.ReadAt),
		CreatedAt: domain.NormalizeTime(createdAt),
		UpdatedAt: domain.NormalizeTime(updatedAt),
	}
}

// validate checks the input rules the OpenAPI schema cannot express and
// returns domain.InvalidArgument with every problem (field names are JSON
// pointers, like the request validator's). Add business rules here.
func (in BookmarkInput) validate() error {
	var errs []domain.FieldError
	errs = append(errs, domain.CheckTimePtr("/read_at", in.ReadAt)...)
	if len(errs) > 0 {
		return domain.InvalidArgument(errs...)
	}
	return nil
}

// BookmarkService is the business logic of bookmarks.
type BookmarkService struct {
	repo  BookmarkRepository
	tx    TxRunner
	clock Clock
	newID IDGenerator
}

// NewBookmarkService returns a BookmarkService. Production code passes Now and
// NewID; tests pass a fixed clock and deterministic IDs.
func NewBookmarkService(repo BookmarkRepository, tx TxRunner, clock Clock, newID IDGenerator) *BookmarkService {
	return &BookmarkService{repo: repo, tx: tx, clock: clock, newID: newID}
}

// Create stores a new bookmark with a fresh ID and CreatedAt = UpdatedAt = now.
// The write runs in a transaction like Update's: add writes that must
// commit with it inside Run, side effects (Enqueue) after Run returns.
func (s *BookmarkService) Create(ctx context.Context, in BookmarkInput) (domain.Bookmark, error) {
	if err := in.validate(); err != nil {
		return domain.Bookmark{}, err
	}
	id, err := s.newID()
	if err != nil {
		return domain.Bookmark{}, err
	}
	now := s.clock()
	item := in.bookmark(id, now, now)
	if err := s.tx.Run(ctx, func(ctx context.Context) error {
		return s.repo.Create(ctx, item)
	}); err != nil {
		return domain.Bookmark{}, err
	}
	return item, nil
}

// Get returns the bookmark with the given ID, or domain.ErrNotFound.
func (s *BookmarkService) Get(ctx context.Context, id uuid.UUID) (domain.Bookmark, error) {
	return s.repo.Get(ctx, id)
}

// List returns one page of bookmarks, newest first. p.Limit 0 means
// domain.DefaultLimit.
func (s *BookmarkService) List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Bookmark], error) {
	p, err := listParams(p)
	if err != nil {
		return domain.Page[domain.Bookmark]{}, err
	}
	return s.repo.List(ctx, p)
}

// Update replaces every client-writable field of an existing bookmark, keeps
// its CreatedAt and sets UpdatedAt = now. A missing ID is domain.ErrNotFound.
func (s *BookmarkService) Update(ctx context.Context, id uuid.UUID, in BookmarkInput) (domain.Bookmark, error) {
	if err := in.validate(); err != nil {
		return domain.Bookmark{}, err
	}
	now := s.clock()
	var item domain.Bookmark
	err := s.tx.Run(ctx, func(ctx context.Context) error {
		cur, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		item = in.bookmark(id, cur.CreatedAt, now)
		return s.repo.Update(ctx, item)
	})
	if err != nil {
		return domain.Bookmark{}, err
	}
	return item, nil
}

// Delete removes the bookmark with the given ID, or returns domain.ErrNotFound.
func (s *BookmarkService) Delete(ctx context.Context, id uuid.UUID) error {
	return s.repo.Delete(ctx, id)
}
