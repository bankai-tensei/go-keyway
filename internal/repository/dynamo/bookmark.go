package dynamo

import (
	"context"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	gen "github.com/bankai-tensei/go-keyway/internal/gen/dynamo"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

// BookmarkRepository stores domain.Bookmark in the bookmarks table
// (db/dynamo/bookmarks.yaml).
//
// gen.BookmarksItem has the same fields in the same order as
// domain.Bookmark, so the two convert into each other directly; if the
// declaration and the entity drift apart, the conversions stop compiling.
type BookmarkRepository struct {
	t gen.BookmarksTable
}

// NewBookmarkRepository returns a BookmarkRepository on db.
func NewBookmarkRepository(db ddb.DB) *BookmarkRepository {
	return &BookmarkRepository{t: gen.NewBookmarksTable(db)}
}

// Create stores a new bookmark. An existing ID → domain.ErrConflict.
func (r *BookmarkRepository) Create(ctx context.Context, x domain.Bookmark) error {
	return mapErr("create bookmark", x.ID, r.t.Create(ctx, gen.BookmarksItem(x)))
}

// Get returns a bookmark (strongly consistent), or domain.ErrNotFound.
func (r *BookmarkRepository) Get(ctx context.Context, id uuid.UUID) (domain.Bookmark, error) {
	it, err := r.t.Get(ctx, id)
	if err != nil {
		return domain.Bookmark{}, mapErr("get bookmark", id, err)
	}
	return domain.Bookmark(it), nil
}

// List returns one page of bookmarks, newest ID first (eventually
// consistent).
func (r *BookmarkRepository) List(ctx context.Context, p domain.ListParams) (domain.Page[domain.Bookmark], error) {
	query := func(ctx context.Context, after *uuid.UUID, limit int) ([]gen.BookmarksItem, error) {
		return r.t.QueryList(ctx, gen.BookmarksListQuery{After: after, Limit: limit})
	}
	toDomain := func(it gen.BookmarksItem) domain.Bookmark { return domain.Bookmark(it) }
	id := func(x domain.Bookmark) uuid.UUID { return x.ID }
	return list(ctx, "list bookmarks", p, query, toDomain, id)
}

// Update replaces every field of an existing bookmark, or returns
// domain.ErrNotFound without creating it.
func (r *BookmarkRepository) Update(ctx context.Context, x domain.Bookmark) error {
	return mapErr("update bookmark", x.ID, r.t.Replace(ctx, gen.BookmarksItem(x)))
}

// Delete removes a bookmark, or returns domain.ErrNotFound.
func (r *BookmarkRepository) Delete(ctx context.Context, id uuid.UUID) error {
	return mapErr("delete bookmark", id, r.t.Delete(ctx, id))
}
