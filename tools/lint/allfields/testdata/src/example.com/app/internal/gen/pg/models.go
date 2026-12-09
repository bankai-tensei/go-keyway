package pg

import xpg "example.com/pg"

type Book struct {
	ID    string
	Title string
	Shelf *string
}

type CreateBookParams struct {
	ID    string
	Title string
	Shelf *string
}

type CreateNoteParams struct {
	ID   string
	Body xpg.Text
}
