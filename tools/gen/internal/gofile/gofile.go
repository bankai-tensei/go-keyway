// Package gofile formats generated and edited Go source exactly as the
// linter expects (gofmt + goimports with the module's local prefix), and
// inserts lines at gen:insert markers.
package gofile

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/imports"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/markers"
)

// LocalPrefix is the module path: imports under it form the last import
// group (.golangci.yml formatters.settings.goimports.local-prefixes).
const LocalPrefix = "github.com/bankai-tensei/go-keyway"

func init() { imports.LocalPrefix = LocalPrefix }

// Format returns src formatted like gofmt + goimports. Imports that are
// not used are removed first, so templates may list a superset of the
// imports they need. It does not search for missing imports.
func Format(filename string, src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("%s: generated code does not parse: %w", filename, err)
	}
	used := usedPackages(f)
	type unused struct{ local, path string }
	var drop []unused
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := importName(imp, p)
		if name == "_" || name == "." || used[name] {
			continue
		}
		local := ""
		if imp.Name != nil {
			local = imp.Name.Name
		}
		drop = append(drop, unused{local, p})
	}
	for _, d := range drop { // DeleteNamedImport edits f.Imports
		astutil.DeleteNamedImport(fset, f, d.local, d.path)
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	out, err := imports.Process(filename, buf.Bytes(), &imports.Options{
		Comments: true, TabIndent: true, TabWidth: 8, FormatOnly: true,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	return out, nil
}

// Gofmt returns src formatted like gofmt, without touching the imports.
// Use it for hand-written files the generator only inserts lines into,
// whose imports may not follow the path-base naming convention Format
// relies on (infra/stack.go imports github.com/aws/aws-cdk-go/awscdk/v2
// as awscdk).
func Gofmt(filename string, src []byte) ([]byte, error) {
	out, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	return out, nil
}

// importName is the name an import is referred to by. Without an explicit
// name it is the last path element (every package this repository's
// templates import follows that convention).
func importName(imp *ast.ImportSpec, p string) string {
	if imp.Name != nil {
		return imp.Name.Name
	}
	return path.Base(p)
}

// usedPackages returns the identifiers used as the X of a selector
// expression (pkg.Name), a superset of the imported packages in use.
func usedPackages(f *ast.File) map[string]bool {
	used := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	return used
}

// AddImport returns src with the import added (if missing). name may be
// empty. The result is not formatted; pass it through Format.
func AddImport(filename string, src []byte, name, importPath string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	if !astutil.AddNamedImport(fset, f, name, importPath) {
		return src, nil
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, f); err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	return buf.Bytes(), nil
}

// MarkerLine returns the 1-based line of the marker comment in src and its
// indentation, or an error unless it occurs exactly once.
func MarkerLine(filename string, src []byte, marker string) (int, string, error) {
	want := markers.Prefix + marker
	line, indent, count := 0, "", 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.TrimSpace(l) == want {
			count++
			line, indent = i+1, l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		}
	}
	switch count {
	case 1:
		return line, indent, nil
	case 0:
		return 0, "", fmt.Errorf("%s: marker %q not found; restore it (see docs/agents/gen.md 「ジェネレータの差し込みマーカー」) and run `go run ./tools/gen check`", filename, want)
	default:
		return 0, "", fmt.Errorf("%s: marker %q appears %d times, expected once; run `go run ./tools/gen check`", filename, want, count)
	}
}

// Insert returns src with lines inserted immediately above the marker,
// indented like the marker. It fails unless the marker occurs exactly once
// or if any of the lines is already in the file (compared without
// surrounding white space, since gofmt realigns them).
func Insert(filename string, src []byte, marker string, lines ...string) ([]byte, error) {
	at, indent, err := MarkerLine(filename, src, marker)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for l := range strings.SplitSeq(string(src), "\n") {
		have[squash(l)] = true
	}
	all := strings.Split(string(src), "\n")
	var add []string
	for _, l := range lines {
		if have[squash(l)] {
			return nil, fmt.Errorf("%s: %q is already there; the resource seems to be wired already (remove it or choose another name)", filename, strings.TrimSpace(l))
		}
		add = append(add, indent+l)
	}
	out := append([]string{}, all[:at-1]...)
	out = append(out, add...)
	out = append(out, all[at-1:]...)
	return []byte(strings.Join(out, "\n")), nil
}

// squash removes all white space, so a line matches however gofmt aligned it.
func squash(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// TopLevelNames returns the names declared at package level in src
// (types, functions without receivers, vars and consts).
func TopLevelNames(filename string, src []byte) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}
	var out []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				out = append(out, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					out = append(out, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.Name != "_" {
							out = append(out, n.Name)
						}
					}
				}
			}
		}
	}
	return out, nil
}

// PackageClause returns the package name declared in src.
func PackageClause(filename string, src []byte) (string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.PackageClauseOnly)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filename, err)
	}
	return f.Name.Name, nil
}
