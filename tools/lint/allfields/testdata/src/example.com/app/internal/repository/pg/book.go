package pg

import (
	"example.com/app/internal/domain"
	pggen "example.com/app/internal/gen/pg"
)

// Types are named as the file imports them (pggen, not pg: pg would read
// as this package, internal/repository/pg).
func create(x domain.Book) pggen.CreateBookParams {
	return pggen.CreateBookParams{ID: x.ID, Title: x.Title} // want `allfields: this pggen.CreateBookParams literal does not set Shelf`
}

func bookFromRow(row pggen.Book) domain.Book { // want `allfields: bookFromRow never reads row.Shelf \(of pggen.Book\)`
	return domain.Book{ID: row.ID, Title: row.Title, Shelf: nil}
}

func bookFromRowOK(row pggen.Book) domain.Book {
	return domain.Book{ID: row.ID, Title: row.Title, Shelf: row.Shelf}
}

// A package the file does not import, whose name means something else here
// (this package is pg too), is named by its import path.
func createNote() pggen.CreateNoteParams {
	return pggen.CreateNoteParams{ID: "x"} // want `allfields: this pggen.CreateNoteParams literal does not set Body: .*\(Body: example.com/pg.Text\{\}\)`
}
