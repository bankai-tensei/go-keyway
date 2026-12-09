package handler

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// NoteHandler serves /notes.
type NoteHandler struct {
	svc *service.NoteService
}

// NewNoteHandler returns a NoteHandler.
func NewNoteHandler(svc *service.NoteService) NoteHandler {
	return NoteHandler{svc: svc}
}

// ListNotes serves GET /notes.
func (h NoteHandler) ListNotes(ctx context.Context, req api.ListNotesRequestObject) (api.ListNotesResponseObject, error) {
	page, err := h.svc.List(ctx, domain.ListParams{Cursor: value(req.Params.Cursor), Limit: value(req.Params.Limit)})
	if err != nil {
		return nil, err
	}
	return api.ListNotes200JSONResponse(noteListResponse(page)), nil
}

// CreateNote serves POST /notes.
func (h NoteHandler) CreateNote(ctx context.Context, req api.CreateNoteRequestObject) (api.CreateNoteResponseObject, error) {
	item, err := h.svc.Create(ctx, noteInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return api.CreateNote201JSONResponse(noteResponse(item)), nil
}

// GetNote serves GET /notes/{id}.
func (h NoteHandler) GetNote(ctx context.Context, req api.GetNoteRequestObject) (api.GetNoteResponseObject, error) {
	item, err := h.svc.Get(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return api.GetNote200JSONResponse(noteResponse(item)), nil
}

// UpdateNote serves PUT /notes/{id}.
func (h NoteHandler) UpdateNote(ctx context.Context, req api.UpdateNoteRequestObject) (api.UpdateNoteResponseObject, error) {
	item, err := h.svc.Update(ctx, req.ID, noteInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return api.UpdateNote200JSONResponse(noteResponse(item)), nil
}

// DeleteNote serves DELETE /notes/{id}.
func (h NoteHandler) DeleteNote(ctx context.Context, req api.DeleteNoteRequestObject) (api.DeleteNoteResponseObject, error) {
	if err := h.svc.Delete(ctx, req.ID); err != nil {
		return nil, err
	}
	return api.DeleteNote204Response{}, nil
}

// noteInput maps the request body to the service input.
func noteInput(b api.NoteInput) service.NoteInput {
	return service.NoteInput{
		Title:       b.Title,
		Body:        b.Body,
		PublishedAt: b.PublishedAt,
	}
}

// noteResponse maps the entity to the response body.
func noteResponse(x domain.Note) api.Note {
	return api.Note{
		ID:          x.ID,
		Title:       x.Title,
		Body:        x.Body,
		PublishedAt: x.PublishedAt,
		CreatedAt:   x.CreatedAt,
		UpdatedAt:   x.UpdatedAt,
	}
}

// noteListResponse maps a page of entities to the response body.
func noteListResponse(p domain.Page[domain.Note]) api.NoteList {
	items := make([]api.Note, 0, len(p.Items))
	for _, x := range p.Items {
		items = append(items, noteResponse(x))
	}
	return api.NoteList{Items: items, NextCursor: optional(p.NextCursor)}
}
