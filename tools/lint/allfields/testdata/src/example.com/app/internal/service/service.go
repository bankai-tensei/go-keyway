package service

import "example.com/app/internal/domain"

type BookInput struct {
	Title string
	Shelf *string
}

// book: the literal must set every field of domain.Book.
func (in BookInput) book(id string) domain.Book {
	return domain.Book{ // want `allfields: this domain.Book literal does not set Shelf: .*\(Shelf: nil\)`
		ID:    id,
		Title: in.Title,
	}
}

func (in BookInput) bookOK(id string) domain.Book {
	return domain.Book{ID: id, Title: in.Title, Shelf: in.Shelf}
}

// validate reads only some fields: parameters and receivers of service and
// domain types are not read-checked.
func (in BookInput) validate() error {
	_ = in.Title
	return nil
}

func zero() (domain.Book, error) { return domain.Book{}, nil } // empty literal: fine

func errs() []domain.FieldError {
	return []domain.FieldError{{Field: "/title", Message: "x"}, {Field: "/shelf"}} // want `allfields: this domain.FieldError literal does not set Message: .*\(Message: ""\)`
}

func unkeyed() domain.ListParams { return domain.ListParams{"", 1} }

type BookService struct {
	repo  int
	clock int
}

// Types of the package itself are not boundary types.
func NewBookService(repo int) *BookService { return &BookService{repo: repo} }
