// Package repocheck reports repository methods that no contract test
// calls (gen check, make lint).
//
// Every exported method of an exported type declared in a non-test file of
// internal/repository/pg or internal/repository/dynamo must be called from
// some *_contract_test.go file of the same package (docs/agents/postgres.md 「クエリを足す」,
// docs/agents/extending.md 「リソースの手書きの拡張」). The generated CRUD methods (Create, Get,
// List, Update, Delete of <R>Repository) count as called when a contract
// test of the package references contracttest.<R>Harness: RunCRUD calls
// them through the harness.
//
// The check is syntactic, by name, so it errs towards silence: a method
// counts as called when ANY selector with its name (x.CountOverlapping, a
// method value too) appears in a contract test of the package, whatever
// x's type. It does not judge what the test asserts.
package repocheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Dirs are the repository packages checked (those that exist).
var Dirs = []string{"internal/repository/pg", "internal/repository/dynamo"}

// crud are the methods contracttest.RunCRUD calls through a harness.
var crud = []string{"Create", "Get", "List", "Update", "Delete"}

type method struct {
	pos       token.Position
	typ, name string
}

// Untested returns one problem per exported repository method that no
// contract test of its package calls, in file and line order.
func Untested(root string) ([]string, error) {
	var problems []string
	for _, dir := range Dirs {
		abs := filepath.Join(root, filepath.FromSlash(dir))
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			continue
		}
		more, err := untestedIn(root, dir)
		if err != nil {
			return nil, err
		}
		problems = append(problems, more...)
	}
	return problems, nil
}

func untestedIn(root, dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.go"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	fset := token.NewFileSet()
	types := map[string]bool{} // exported types declared in non-test files
	var methods []method
	called := map[string]bool{}  // selector names in contract tests
	harness := map[string]bool{} // <R>Repository types covered by contracttest.<R>Harness
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		base := filepath.Base(path)
		switch {
		case strings.HasSuffix(base, "_contract_test.go"):
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				called[sel.Sel.Name] = true
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == contracttestName(f) {
					if r, ok := strings.CutSuffix(sel.Sel.Name, "Harness"); ok && r != "" {
						harness[r+"Repository"] = true
					}
				}
				return true
			})
		case strings.HasSuffix(base, "_test.go"):
		default:
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.IsExported() {
							types[ts.Name.Name] = true
						}
					}
				case *ast.FuncDecl:
					if d.Recv == nil || len(d.Recv.List) != 1 || !d.Name.IsExported() {
						continue
					}
					if typ := receiverType(d.Recv.List[0].Type); typ != "" {
						methods = append(methods, method{fset.Position(d.Name.Pos()), typ, d.Name.Name})
					}
				}
			}
		}
	}
	var problems []string
	for _, m := range methods {
		if !types[m.typ] || called[m.name] || (harness[m.typ] && slices.Contains(crud, m.name)) {
			continue
		}
		rel, err := filepath.Rel(root, m.pos.Filename)
		if err != nil {
			rel = m.pos.Filename
		}
		problems = append(problems, fmt.Sprintf(
			"%s:%d: %s.%s is not called by any _contract_test.go in %s: every repository method needs a contract test on the real store "+
				"(add it to %s_contract_test.go; docs/agents/postgres.md 「クエリを足す」, docs/agents/extending.md 「リソースの手書きの拡張」)",
			filepath.ToSlash(rel), m.pos.Line, m.typ, m.name, dir, strings.TrimSuffix(filepath.ToSlash(rel), ".go")))
	}
	return problems, nil
}

// contracttestName is the name under which f imports the contracttest
// package ("" if it does not).
func contracttestName(f *ast.File) string {
	for _, imp := range f.Imports {
		if !strings.HasSuffix(strings.Trim(imp.Path.Value, `"`), "/internal/repository/contracttest") {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return "contracttest"
	}
	return ""
}

// receiverType is T for receivers T, *T, T[P] and *T[P].
func receiverType(e ast.Expr) string {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverType(t.X)
	case *ast.IndexListExpr:
		return receiverType(t.X)
	}
	return ""
}
