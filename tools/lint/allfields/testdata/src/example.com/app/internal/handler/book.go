package handler

import (
	"example.com/app/internal/domain"
	"example.com/app/internal/gen/api"
	"example.com/app/internal/service"
)

type BookHandler struct{}

// ListBooks never reads the new query parameter.
func (h BookHandler) ListBooks(req api.ListBooksRequestObject) domain.ListParams { // want `allfields: ListBooks never reads req.Params.Status \(of api.ListBooksRequestObject\)`
	return domain.ListParams{Cursor: value(req.Params.Cursor), Limit: value(req.Params.Limit)}
}

// CreateBook passes the body on whole: that counts as reading it.
func (h BookHandler) CreateBook(req api.CreateBookRequestObject) service.BookInput {
	return bookInput(*req.Body)
}

func (h BookHandler) CreateBookPartly(req api.CreateBookRequestObject) string { // want `allfields: CreateBookPartly never reads req.Body.Shelf \(of api.CreateBookRequestObject\)`
	return req.Body.Title
}

func (h BookHandler) DeleteBook(req api.ListBooksRequestObject) api.DeleteBook204Response { // want `never reads req.Params.Cursor, req.Params.Limit, req.Params.Status`
	return api.DeleteBook204Response{}
}

func (h BookHandler) Params(req api.ListBooksRequestObject) api.ListBooksParams {
	p := req.Params // a whole use
	return p
}

// bookInput drops the input's Shelf: both the literal and the read are reported.
func bookInput(b api.BookInput) service.BookInput { // want `allfields: bookInput never reads b.Shelf \(of api.BookInput\)`
	return service.BookInput{ // want `allfields: this service.BookInput literal does not set Shelf`
		Title: b.Title,
	}
}

func bookResponse(x domain.Book) api.Book {
	return api.Book{ // want `allfields: this api.Book literal does not set Shelf`
		ID:    x.ID,
		Title: x.Title,
	}
}

func bookResponseOK(x domain.Book) api.Book {
	return api.Book{ID: x.ID, Title: x.Title, Shelf: nil}
}

func value[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
