package api

type Book struct {
	ID    string
	Title string
	Shelf *string
}

type BookInput struct {
	Title string
	Shelf *string
}

type ListBooksParams struct {
	Cursor *string
	Limit  *int
	Status *string
}

type ListBooksRequestObject struct {
	Params ListBooksParams
}

type CreateBookJSONRequestBody = BookInput

type CreateBookRequestObject struct {
	Body *CreateBookJSONRequestBody
}

type DeleteBook204Response struct{}
