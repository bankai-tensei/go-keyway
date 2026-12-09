package app

import (
	"example.com/app/internal/handler"
	"example.com/app/internal/platform/x"
	"example.com/app/internal/service"
)

func deps(s *service.BookService) handler.Deps {
	_ = x.Config{A: 1}                  // other packages: not checked
	return handler.Deps{BookService: s} // want `allfields: this handler.Deps literal does not set LoanService`
}
