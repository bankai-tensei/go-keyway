package domain

type Book struct {
	ID    string
	Title string
	Shelf *string
}

type ListParams struct {
	Cursor string
	Limit  int
}

type FieldError struct {
	Field   string
	Message string
}
