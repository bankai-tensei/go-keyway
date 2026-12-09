package dynamo

import (
	"example.com/app/internal/domain"
	gen "example.com/app/internal/gen/dynamo"
)

func item(x domain.Book) gen.BooksItem {
	return gen.BooksItem{ID: x.ID, Title: x.Title} // want `allfields: this gen.BooksItem literal does not set Shelf`
}

func conv(x domain.Book) gen.BooksItem { return gen.BooksItem(x) } // a conversion: the compiler checks it

// Query options are not data.
func query() gen.BooksListQuery { return gen.BooksListQuery{Limit: 1} }
