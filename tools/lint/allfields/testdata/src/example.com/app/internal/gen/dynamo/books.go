package dynamo

type BooksItem struct {
	ID    string
	Title string
	Shelf *string
}

type BooksListQuery struct {
	After     *string
	Limit     int
	Ascending bool
}
