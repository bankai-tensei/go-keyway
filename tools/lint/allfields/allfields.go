// Package allfields defines an analyzer that catches a field silently
// dropped at a layer boundary.
//
// Rule (AGENTS.md 「フィールドを足す・変える」): the code that copies a
// value from one layer's type to the next names every field, in both
// directions.
//
//  1. Writing: a keyed composite literal of a boundary type must set every
//     exported field. Which types are boundary types depends on the package
//     the literal is in (test files are not checked):
//
//     internal/handler/...         api.* (internal/gen/api), service.*, domain.*
//     internal/service             domain.*
//     internal/repository/pg       pggen.* (internal/gen/pg), domain.*
//     internal/repository/dynamo   gen.* (internal/gen/dynamo), domain.*
//     internal/app                 handler.* (handler.Deps)
//
//     An empty literal (T{}, a zero value) is not checked.
//
//  2. Reading: in internal/handler/..., internal/repository/pg and
//     internal/repository/dynamo, a function parameter whose type is a
//     struct generated from the API or the store (api.*, pggen.*, gen.*;
//     or a pointer to one) must have every field read, through nested
//     structs too (req.Params.Cursor). Passing the value (or a field of
//     it) on as a whole counts as reading all of it: the function it is
//     passed to is checked in turn.
//
// Why: adding a property to api/openapi.yaml, a column to db/queries or an
// attribute to db/dynamo/*.yaml and running make generate adds a field to
// the generated type, but a literal that omits it still compiles, and so
// does a handler that never reads a new request field. The API would then
// accept and silently discard the value (or always answer null). The
// compiler checks the dynamo item ⇄ domain conversions (identical field
// lists) but not keyed literals or field reads; this analyzer closes that
// gap for both stores, for generated and hand-written resources alike.
// The chain of reports leads through every layer: api.Note's new field
// needs domain.Note's, whose literals need service.NoteInput's, ...
//
// Fix: set the field (Shelf: x.Shelf), or set it explicitly to its zero
// value (Shelf: nil) when leaving it empty is intended; read the request
// field and pass it on, or remove it from api/openapi.yaml. There is no
// suppression comment: an explicit zero value documents the intent.
//
// Not checked: unkeyed literals (the compiler already requires every
// field), test files, types of other packages (platform configuration,
// ...), and parameters of domain or service types (service.<R>Input's
// validate reads only the fields it validates).
package allfields

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer reports boundary literals that omit a field and boundary
// parameters whose fields are not all read.
var Analyzer = &analysis.Analyzer{
	Name: "allfields",
	Doc:  "checks that layer-boundary conversions name every field: keyed literals of api/service/domain/sqlc/dynamo types set every field, and generated API/store values received as parameters have every field read (AGENTS.md 「フィールドを足す・変える」), so a field added to the schema cannot be dropped silently",
	Run:  run,
}

// scope is what the analyzer checks in one package.
type scope struct {
	// literal: packages (path suffixes) whose struct literals must be complete.
	literal []string
	// read: packages whose struct parameters must be read completely.
	read []string
}

const (
	pkgAPI      = "internal/gen/api"
	pkgPG       = "internal/gen/pg"
	pkgDynamo   = "internal/gen/dynamo"
	pkgDomain   = "internal/domain"
	pkgService  = "internal/service"
	pkgHandler  = "internal/handler"
	pkgPGRepo   = "internal/repository/pg"
	pkgDynRepo  = "internal/repository/dynamo"
	pkgApp      = "internal/app"
	pkgJobHand  = "internal/handler/job"
	pkgCronHand = "internal/handler/cron"
)

func scopeOf(path string) (scope, bool) {
	switch {
	case keyway.PathIs(path, pkgHandler), keyway.PathIs(path, pkgJobHand), keyway.PathIs(path, pkgCronHand):
		return scope{literal: []string{pkgAPI, pkgService, pkgDomain}, read: []string{pkgAPI}}, true
	case keyway.PathIs(path, pkgService):
		return scope{literal: []string{pkgDomain}}, true
	case keyway.PathIs(path, pkgPGRepo):
		return scope{literal: []string{pkgPG, pkgDomain}, read: []string{pkgPG}}, true
	case keyway.PathIs(path, pkgDynRepo):
		return scope{literal: []string{pkgDynamo, pkgDomain}, read: []string{pkgDynamo}}, true
	case keyway.PathIs(path, pkgApp):
		return scope{literal: []string{pkgHandler}}, true
	}
	return scope{}, false
}

func inAny(pkg *types.Package, suffixes []string) bool {
	if pkg == nil {
		return false
	}
	for _, s := range suffixes {
		if keyway.PathIs(pkg.Path(), s) {
			return true
		}
	}
	return false
}

// boundaryStruct returns the named struct type behind t (after aliases and
// one pointer) if it is declared in one of pkgs.
func boundaryStruct(t types.Type, pkgs []string, derefPointer bool) (*types.Named, *types.Struct) {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok && derefPointer {
		t = types.Unalias(p.Elem())
	}
	n, ok := t.(*types.Named)
	if !ok || !inAny(n.Obj().Pkg(), pkgs) {
		return nil, nil
	}
	if keyway.PathIs(n.Obj().Pkg().Path(), pkgDynamo) && strings.HasSuffix(n.Obj().Name(), "Query") {
		return nil, nil // query options (Ascending, Limit, After), not data
	}
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return nil, nil
	}
	return n, st
}

func run(pass *analysis.Pass) (any, error) {
	sc, ok := scopeOf(pass.Pkg.Path())
	if !ok {
		return nil, nil
	}
	for _, f := range pass.Files {
		if keyway.IsTestFile(pass.Fset.Position(f.Pos()).Filename) {
			continue
		}
		q := fileQualifier(pass, f)
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CompositeLit:
				checkLiteral(pass, sc, q, n)
			case *ast.FuncDecl:
				if len(sc.read) > 0 && n.Body != nil {
					checkReads(pass, sc, q, n)
				}
			}
			return true
		})
	}
	return nil, nil
}

// fileQualifier names packages in reports the way the file f does: by its
// import name (pggen for `pggen ".../internal/gen/pg"`, not pg, which
// would read as internal/repository/pg), nothing for the file's own
// package and dot imports. A package the file does not import is named by
// its package name, or by its full import path when that name already
// means another package in the file (an import, or the file's own package).
func fileQualifier(pass *analysis.Pass, f *ast.File) types.Qualifier {
	local := map[string]string{}                    // import path → name in f
	taken := map[string]bool{pass.Pkg.Name(): true} // names that already mean something in f
	for _, imp := range f.Imports {
		// The PkgName is in Defs for a named import, in Implicits otherwise
		// (and for dot and blank imports).
		obj := pass.TypesInfo.Implicits[imp]
		if imp.Name != nil && pass.TypesInfo.Defs[imp.Name] != nil {
			obj = pass.TypesInfo.Defs[imp.Name]
		}
		pn, ok := obj.(*types.PkgName)
		if !ok {
			continue
		}
		name := pn.Name()
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "_" {
			continue
		}
		local[pn.Imported().Path()] = name
		taken[name] = true
	}
	return func(p *types.Package) string {
		if p == pass.Pkg {
			return ""
		}
		if name, ok := local[p.Path()]; ok {
			if name == "." {
				return ""
			}
			return name
		}
		if taken[p.Name()] {
			return p.Path()
		}
		return p.Name()
	}
}

func typeName(n *types.Named, q types.Qualifier) string {
	return types.TypeString(n, q)
}

func checkLiteral(pass *analysis.Pass, sc scope, q types.Qualifier, lit *ast.CompositeLit) {
	if len(lit.Elts) == 0 {
		return // T{}: a deliberate zero value
	}
	if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); !keyed {
		return // unkeyed: the compiler requires every field
	}
	n, st := boundaryStruct(pass.TypesInfo.TypeOf(lit), sc.literal, false)
	if n == nil {
		return
	}
	set := map[string]bool{}
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok {
				set[id.Name] = true
			}
		}
	}
	var missing []*types.Var
	for f := range st.Fields() {
		if f.Exported() && !set[f.Name()] {
			missing = append(missing, f)
		}
	}
	if len(missing) == 0 {
		return
	}
	names := make([]string, len(missing))
	for i, f := range missing {
		names[i] = f.Name()
	}
	pass.Reportf(lit.Pos(), "allfields: this %s literal does not set %s: a field left out of a boundary conversion is silently dropped. Set it (%s: <value>), or to its zero value explicitly (%s: %s) if empty is intended (AGENTS.md 「フィールドを足す・変える」)",
		typeName(n, q), strings.Join(names, ", "), names[0], names[0], zeroExample(missing[0].Type(), q))
}

// zeroExample is the zero value of t as it would be written in a literal.
func zeroExample(t types.Type, q types.Qualifier) string {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsBoolean != 0:
			return "false"
		case u.Info()&types.IsString != 0:
			return `""`
		case u.Info()&types.IsNumeric != 0:
			return "0"
		}
	case *types.Pointer, *types.Slice, *types.Map, *types.Interface, *types.Signature, *types.Chan:
		return "nil"
	}
	return types.TypeString(t, q) + "{}"
}

// checkReads reports the fields of fn's boundary parameters that fn never
// reads.
func checkReads(pass *analysis.Pass, sc scope, q types.Qualifier, fn *ast.FuncDecl) {
	type param struct {
		obj    *types.Var
		named  *types.Named
		leaves []string
		read   map[string]bool
	}
	var params []*param
	for _, field := range fn.Type.Params.List {
		for _, name := range field.Names {
			obj, _ := pass.TypesInfo.Defs[name].(*types.Var)
			if obj == nil {
				continue
			}
			n, _ := boundaryStruct(obj.Type(), sc.read, true)
			if n == nil {
				continue
			}
			p := &param{obj: obj, named: n, read: map[string]bool{}}
			p.leaves = leaves(obj.Type(), "", sc.read, nil)
			if len(p.leaves) > 0 {
				params = append(params, p)
			}
		}
	}
	if len(params) == 0 {
		return
	}
	byObj := map[*types.Var]*param{}
	for _, p := range params {
		byObj[p.obj] = p
	}
	// parents of every node in the body, to climb from a use of a param.
	parents := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj, _ := pass.TypesInfo.Uses[id].(*types.Var)
		p := byObj[obj]
		if p == nil {
			return true
		}
		path := climb(pass, parents, id)
		for _, l := range p.leaves {
			if path == "" || l == path || strings.HasPrefix(l, path+".") {
				p.read[l] = true
			}
		}
		return true
	})
	for _, p := range params {
		var missing []string
		for _, l := range p.leaves {
			if !p.read[l] {
				missing = append(missing, p.obj.Name()+"."+l)
			}
		}
		if len(missing) == 0 {
			continue
		}
		pass.Reportf(p.obj.Pos(), "allfields: %s never reads %s (of %s): a field received from the API or the store and not passed on is silently dropped. Read it and map it to the next layer, or remove it from its source (api/openapi.yaml, db/queries, db/dynamo) (AGENTS.md 「フィールドを足す・変える」)",
			fn.Name.Name, strings.Join(missing, ", "), typeName(p.named, q))
	}
}

// climb returns the field path that the use id reads: "" when the whole
// value is used, "Params.Cursor" for id.Params.Cursor (through *, ( )).
func climb(pass *analysis.Pass, parents map[ast.Node]ast.Node, id *ast.Ident) string {
	var path []string
	var cur ast.Node = id
	for {
		parent := parents[cur]
		switch p := parent.(type) {
		case *ast.SelectorExpr:
			if p.X != cur {
				return strings.Join(path, ".")
			}
			sel := pass.TypesInfo.Selections[p]
			if sel == nil || sel.Kind() != types.FieldVal {
				return strings.Join(path, ".") // a method value: the whole value is used
			}
			path = append(path, p.Sel.Name)
			cur = p
		case *ast.StarExpr:
			cur = p
		case *ast.ParenExpr:
			cur = p
		default:
			return strings.Join(path, ".")
		}
	}
}

// leaves lists the exported field paths of t (a struct or pointer to one),
// descending into fields whose type is itself a struct of pkgs.
func leaves(t types.Type, prefix string, pkgs []string, seen []*types.Named) []string {
	n, st := boundaryStruct(t, pkgs, true)
	if n == nil || slices.Contains(seen, n) {
		if prefix == "" {
			return nil
		}
		return []string{prefix}
	}
	seen = append(seen, n)
	var out []string
	for f := range st.Fields() {
		if !f.Exported() {
			continue
		}
		p := f.Name()
		if prefix != "" {
			p = prefix + "." + p
		}
		sub := leaves(f.Type(), p, pkgs, seen)
		if len(sub) == 0 {
			sub = []string{p} // an empty struct field
		}
		out = append(out, sub...)
	}
	if len(out) == 0 && prefix != "" {
		return []string{prefix}
	}
	return out
}
