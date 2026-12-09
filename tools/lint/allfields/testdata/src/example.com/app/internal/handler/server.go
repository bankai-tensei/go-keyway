package handler

import "example.com/app/internal/service"

type Deps struct {
	BookService *service.BookService
	LoanService *service.BookService
}
