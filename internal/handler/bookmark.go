package handler

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// BookmarkHandler serves /bookmarks.
type BookmarkHandler struct {
	svc *service.BookmarkService
}

// NewBookmarkHandler returns a BookmarkHandler.
func NewBookmarkHandler(svc *service.BookmarkService) BookmarkHandler {
	return BookmarkHandler{svc: svc}
}

// ListBookmarks serves GET /bookmarks.
func (h BookmarkHandler) ListBookmarks(ctx context.Context, req api.ListBookmarksRequestObject) (api.ListBookmarksResponseObject, error) {
	page, err := h.svc.List(ctx, domain.ListParams{Cursor: value(req.Params.Cursor), Limit: value(req.Params.Limit)})
	if err != nil {
		return nil, err
	}
	return api.ListBookmarks200JSONResponse(bookmarkListResponse(page)), nil
}

// CreateBookmark serves POST /bookmarks.
func (h BookmarkHandler) CreateBookmark(ctx context.Context, req api.CreateBookmarkRequestObject) (api.CreateBookmarkResponseObject, error) {
	item, err := h.svc.Create(ctx, bookmarkInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return api.CreateBookmark201JSONResponse(bookmarkResponse(item)), nil
}

// GetBookmark serves GET /bookmarks/{id}.
func (h BookmarkHandler) GetBookmark(ctx context.Context, req api.GetBookmarkRequestObject) (api.GetBookmarkResponseObject, error) {
	item, err := h.svc.Get(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return api.GetBookmark200JSONResponse(bookmarkResponse(item)), nil
}

// UpdateBookmark serves PUT /bookmarks/{id}.
func (h BookmarkHandler) UpdateBookmark(ctx context.Context, req api.UpdateBookmarkRequestObject) (api.UpdateBookmarkResponseObject, error) {
	item, err := h.svc.Update(ctx, req.ID, bookmarkInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return api.UpdateBookmark200JSONResponse(bookmarkResponse(item)), nil
}

// DeleteBookmark serves DELETE /bookmarks/{id}.
func (h BookmarkHandler) DeleteBookmark(ctx context.Context, req api.DeleteBookmarkRequestObject) (api.DeleteBookmarkResponseObject, error) {
	if err := h.svc.Delete(ctx, req.ID); err != nil {
		return nil, err
	}
	return api.DeleteBookmark204Response{}, nil
}

// bookmarkInput maps the request body to the service input.
func bookmarkInput(b api.BookmarkInput) service.BookmarkInput {
	return service.BookmarkInput{
		URL:      b.URL,
		Title:    b.Title,
		Archived: b.Archived,
		ReadAt:   b.ReadAt,
	}
}

// bookmarkResponse maps the entity to the response body.
func bookmarkResponse(x domain.Bookmark) api.Bookmark {
	return api.Bookmark{
		ID:        x.ID,
		URL:       x.URL,
		Title:     x.Title,
		Archived:  x.Archived,
		ReadAt:    x.ReadAt,
		CreatedAt: x.CreatedAt,
		UpdatedAt: x.UpdatedAt,
	}
}

// bookmarkListResponse maps a page of entities to the response body.
func bookmarkListResponse(p domain.Page[domain.Bookmark]) api.BookmarkList {
	items := make([]api.Bookmark, 0, len(p.Items))
	for _, x := range p.Items {
		items = append(items, bookmarkResponse(x))
	}
	return api.BookmarkList{Items: items, NextCursor: optional(p.NextCursor)}
}
