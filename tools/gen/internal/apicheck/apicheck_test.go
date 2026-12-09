package apicheck

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// books is a spec with the generated CRUD of books plus a hand-written
// nested operation, laid out as the rule says.
const books = `openapi: 3.0.3
paths:
  /healthz:
    get:
      operationId: getHealthz
      tags: [health]
      responses:
        "200": {content: {application/json: {schema: {$ref: "#/components/schemas/Health"}}}}
  /books:
    get:
      operationId: listBooks
      tags: [books]
      responses:
        "200": {content: {application/json: {schema: {$ref: "#/components/schemas/BookList"}}}}
    post:
      operationId: createBook
      tags: [books]
      requestBody: {$ref: "#/components/requestBodies/BookInput"}
      responses:
        "400": {$ref: "#/components/responses/BadRequest"}
  /books/{id}:
    get:
      operationId: getBook
      tags: [books]
      responses:
        "200": {content: {application/json: {schema: {$ref: "#/components/schemas/Book"}}}}
  /books/{id}/loans:
    post:
      operationId: createBookLoan
      tags: [books]
      requestBody:
        content: {application/json: {schema: {$ref: "#/components/schemas/BookLoanInput"}}}
components:
  requestBodies:
    BookInput:
      content: {application/json: {schema: {$ref: "#/components/schemas/BookInput"}}}
  responses:
    BadRequest:
      content: {application/problem+json: {schema: {$ref: "#/components/schemas/Problem"}}}
  schemas:
    Health: {type: object}
    Problem: {type: object, properties: {errors: {type: array, items: {$ref: "#/components/schemas/FieldError"}}}}
    FieldError: {type: object}
    Book: {type: object}
    BookList: {type: object, properties: {items: {type: array, items: {$ref: "#/components/schemas/Book"}}}}
    BookInput: {type: object}
    BookLoanInput: {type: object}
`

const crud = `package handler

type BookHandler struct{}

func (BookHandler) ListBooks()  {}
func (BookHandler) CreateBook() {}
func (BookHandler) GetBook()    {}
`

const loans = `package handler

func (BookHandler) CreateBookLoan() {}
`

func tree(t *testing.T, spec string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, s string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(Spec, spec)
	for name, src := range files {
		write(HandlerDir+"/"+name, src)
	}
	return root
}

func check(t *testing.T, root string) []string {
	t.Helper()
	problems, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	return problems
}

func TestFollowingTheRulePasses(t *testing.T) {
	if p := check(t, tree(t, books, map[string]string{"book.go": crud, "book_lending.go": loans})); len(p) != 0 {
		t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
	}
}

// TestExplicitSingular: gen resource news --singular news_item.
func TestExplicitSingular(t *testing.T) {
	spec := `paths:
  /news:
    get: {operationId: listNews, tags: [news]}
    post: {operationId: createNewsItem, tags: [news], responses: {"201": {content: {application/json: {schema: {$ref: "#/components/schemas/NewsItem"}}}}}}
  /news/{id}/publish:
    post: {operationId: publishNewsItem, tags: [news]}
components:
  schemas:
    NewsItem: {type: object}
`
	files := map[string]string{
		"news_item.go":         "package handler\n\ntype NewsItemHandler struct{}\n\nfunc (NewsItemHandler) ListNews() {}\nfunc (NewsItemHandler) CreateNewsItem() {}\n",
		"news_item_publish.go": "package handler\n\nfunc (NewsItemHandler) PublishNewsItem() {}\n",
	}
	if p := check(t, tree(t, spec, files)); len(p) != 0 {
		t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
	}
}

// TestRepository: the template itself (with or without its samples) follows
// the rule.
func TestRepository(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "..")
	if p := check(t, root); len(p) != 0 {
		t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
	}
}

func TestBreakingTheRuleIsReported(t *testing.T) {
	cases := []struct {
		name  string
		spec  string
		files map[string]string
		want  string
	}{
		{
			name:  "tag of the last segment",
			spec:  strings.Replace(books, "operationId: createBookLoan\n      tags: [books]", "operationId: createBookLoan\n      tags: [loans]", 1),
			files: map[string]string{"book.go": crud, "book_lending.go": loans},
			want:  "POST /books/{id}/loans: tags must be exactly [books]",
		},
		{
			name:  "operationId without the owner",
			spec:  strings.Replace(books, "createBookLoan", "createLoan", 1),
			files: map[string]string{"book.go": crud, "book_lending.go": strings.Replace(loans, "CreateBookLoan", "CreateLoan", 1)},
			want:  `operationId "createLoan" must be a lowercase verb, then Book (or Books`,
		},
		{
			name:  "hand-written method in the generated file",
			spec:  books,
			files: map[string]string{"book.go": crud + loans[len("package handler\n"):]},
			want:  "CreateBookLoan is in book.go; put it in internal/handler/book_<topic>.go",
		},
		{
			name:  "method on another resource's handler",
			spec:  books,
			files: map[string]string{"book.go": crud, "loan.go": "package handler\n\ntype LoanHandler struct{}\n\nfunc (LoanHandler) CreateBookLoan() {}\n"},
			want:  "the handler method CreateBookLoan is on LoanHandler (loan.go); it belongs on BookHandler",
		},
		{
			name:  "schema of no resource",
			spec:  strings.ReplaceAll(books, "BookLoanInput", "LoanInput"),
			files: map[string]string{"book.go": crud, "book_lending.go": loans},
			want:  "components.schemas.LoanInput does not start with the singular of a resource (Book)",
		},
		{
			name:  "path that does not start with a resource",
			spec:  strings.Replace(books, "/books/{id}/loans:", "/lend:", 1),
			files: map[string]string{"book.go": crud, "book_lending.go": loans},
			want:  `POST /lend: the first path segment "lend" is not a plural`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := check(t, tree(t, c.spec, c.files))
			if !strings.Contains(strings.Join(p, "\n"), c.want) {
				t.Fatalf("want a problem containing %q, got:\n%s", c.want, strings.Join(p, "\n"))
			}
			for _, line := range p {
				if !strings.HasSuffix(line, "("+rule+")") {
					t.Errorf("problem does not name the rule: %s", line)
				}
			}
		})
	}
}

// TestUnreferencedSchemas: a schema no operation reaches is reported (the
// <R>Input of a removed operation); one reached only through another
// schema, a response or a request body is not, nor are the shared schemas.
func TestUnreferencedSchemas(t *testing.T) {
	files := map[string]string{"book.go": crud, "book_lending.go": loans}
	// POST /books/{id}/loans removed: BookLoanInput is left over.
	spec := strings.Replace(books, `  /books/{id}/loans:
    post:
      operationId: createBookLoan
      tags: [books]
      requestBody:
        content: {application/json: {schema: {$ref: "#/components/schemas/BookLoanInput"}}}
`, "", 1)
	if spec == books {
		t.Fatal("the fixture changed: the loans operation was not removed")
	}
	p := check(t, tree(t, spec, map[string]string{"book.go": crud}))
	want := "api/openapi.yaml: components.schemas.BookLoanInput is not used by any operation"
	if len(p) != 1 || !strings.HasPrefix(p[0], want) || !strings.HasSuffix(p[0], "(docs/agents/extending.md 「生成した操作を外す」)") {
		t.Fatalf("want exactly one problem starting with %q, got:\n%s", want, strings.Join(p, "\n"))
	}

	// POST /books removed too: its request body component (and the
	// BadRequest response) are no longer reached; BookInput is left over,
	// Problem and FieldError are shared and stay.
	spec = strings.Replace(spec, `    post:
      operationId: createBook
      tags: [books]
      requestBody: {$ref: "#/components/requestBodies/BookInput"}
      responses:
        "400": {$ref: "#/components/responses/BadRequest"}
`, "", 1)
	got := strings.Join(check(t, tree(t, spec, files)), "\n")
	for _, name := range []string{"BookInput", "BookLoanInput"} {
		if !strings.Contains(got, "components.schemas."+name+" is not used") {
			t.Errorf("%s is not reported:\n%s", name, got)
		}
	}
	for _, name := range []string{"Problem", "FieldError", "Health", "Book", "BookList"} {
		if strings.Contains(got, "components.schemas."+name+" is not used") {
			t.Errorf("%s is reported, but it is shared or reached:\n%s", name, got)
		}
	}
}

func TestSnake(t *testing.T) {
	for in, want := range map[string]string{"Book": "book", "BookLoan": "book_loan", "APIKey": "api_key", "UserID": "user_id", "HTTPSURL": "https_url", "createBookLoan": "create_book_loan"} {
		if got := snake(in); got != want {
			t.Errorf("snake(%q) = %q, want %q", in, got, want)
		}
	}
}
