// Command sqlcorder catches the sqlc column-order trap right after sqlc
// generates internal/gen/pg (make generate runs it).
//
//	go run ./tools/lint/sqlcorder [-queries db/queries] [internal/gen/pg]
//
// Rule (docs/agents/postgres.md 「クエリを足す」): a query that selects every column of a table
// lists them in the table's column order, columns added by later
// migrations (ALTER TABLE … ADD COLUMN) last.
//
// Why: sqlc returns the table's model type (pggen.Book) only when the
// select list is exactly the table's columns in table order. Listing an
// added column anywhere else makes it generate a per-query type
// (GetBookRow) with the same fields, and the repository's
// bookFromRow(row pggen.Book) fails with an unexplained compile error
// ("cannot use row (variable of struct type GetBookRow) as Book value").
//
// It reports every struct <Query>Row in internal/gen/pg whose fields are
// exactly a model's fields (same names and types) in another order, and
// prints the select list in the model's order. Exit status 1 if there is
// one, 0 otherwise (also when internal/gen/pg does not exist: no queries).
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

func main() {
	queries := flag.String("queries", "db/queries", "directory of the sqlc query files (for the messages)")
	flag.Parse()
	dir := "internal/gen/pg"
	if flag.NArg() > 0 {
		dir = flag.Arg(0)
	}
	problems, err := Check(dir, *queries)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sqlcorder:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "sqlcorder: %d query(ies) list a table's columns out of order (docs/agents/postgres.md 「クエリを足す」)\n", len(problems))
		os.Exit(1)
	}
}

type field struct{ name, typ string }

type structType struct {
	name   string
	file   string
	fields []field
}

// Check returns one message per out-of-order query in the sqlc output dir.
func Check(dir, queriesDir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var models, rows []structType
	sqlText := map[string]string{} // query name → SQL text (from the generated const)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range gd.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					st, ok := s.Type.(*ast.StructType)
					if !ok {
						continue
					}
					t := structType{name: s.Name.Name, file: name}
					for _, fl := range st.Fields.List {
						var b strings.Builder
						if err := printer.Fprint(&b, fset, fl.Type); err != nil {
							return nil, err
						}
						for _, n := range fl.Names {
							t.fields = append(t.fields, field{n.Name, b.String()})
						}
					}
					switch {
					case name == "models.go":
						models = append(models, t)
					case strings.HasSuffix(name, ".sql.go") && strings.HasSuffix(t.name, "Row"):
						rows = append(rows, t)
					}
				case *ast.ValueSpec:
					if gd.Tok != token.CONST {
						continue
					}
					for i, v := range s.Values {
						lit, ok := v.(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING || i >= len(s.Names) {
							continue
						}
						if txt, err := strconv.Unquote(lit.Value); err == nil {
							if q, ok := queryName(txt); ok {
								sqlText[q] = txt
							}
						}
					}
				}
			}
		}
	}
	var out []string
	for _, r := range rows {
		for _, m := range models {
			if !sameFieldsOtherOrder(r.fields, m.fields) {
				continue
			}
			q := strings.TrimSuffix(r.name, "Row")
			file := filepath.ToSlash(filepath.Join(queriesDir, strings.TrimSuffix(r.file, ".go")))
			out = append(out, fmt.Sprintf(
				"%s: query %s selects every column of the table of model pggen.%s, but not in the table's column order, so sqlc generated a separate type %s instead of returning %s (code that expects %s will not compile: \"cannot use ... %s as ... %s value\").\n"+
					"  List the columns in table order, columns added by later migrations last:\n  SELECT %s",
				file, q, m.name, r.name, m.name, m.name, r.name, m.name, suggest(sqlText[q], r.fields, m.fields)))
		}
	}
	sort.Strings(out)
	return out, nil
}

// queryName returns Q from SQL text that starts with "-- name: Q :kind".
func queryName(sql string) (string, bool) {
	rest, ok := strings.CutPrefix(sql, "-- name: ")
	if !ok {
		return "", false
	}
	name, _, ok := strings.Cut(rest, " ")
	return name, ok
}

func sameFieldsOtherOrder(a, b []field) bool {
	if len(a) != len(b) || slices.Equal(a, b) {
		return false
	}
	key := func(fs []field) []string {
		out := make([]string, len(fs))
		for i, f := range fs {
			out[i] = f.name + " " + f.typ
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(a), key(b))
}

// suggest reorders the query's select list into the model's field order.
// Row field i is select item i. Falls back to the Go field names.
func suggest(sql string, row, model []field) string {
	items := selectList(sql)
	if len(items) != len(row) {
		names := make([]string, len(model))
		for i, f := range model {
			names[i] = "<column of " + f.name + ">"
		}
		return strings.Join(names, ", ")
	}
	byField := map[string]string{}
	for i, f := range row {
		byField[f.name] = items[i]
	}
	out := make([]string, len(model))
	for i, f := range model {
		out[i] = byField[f.name]
	}
	return strings.Join(out, ", ")
}

// selectList returns the items between the first SELECT and its FROM, split
// at top-level commas.
func selectList(sql string) []string {
	upper := strings.ToUpper(sql)
	start := strings.Index(upper, "SELECT")
	if start < 0 {
		return nil
	}
	start += len("SELECT")
	depth := 0
	var items []string
	cur := strings.Builder{}
	for i := start; i < len(sql); i++ {
		c := sql[i]
		if depth == 0 && strings.HasPrefix(upper[i:], "FROM") && (i == 0 || isSpace(sql[i-1])) && (i+4 == len(sql) || isSpace(sql[i+4])) {
			items = append(items, strings.TrimSpace(cur.String()))
			return items
		}
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				items = append(items, strings.TrimSpace(cur.String()))
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(c)
	}
	return nil
}

func isSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' || c == '\r' }
