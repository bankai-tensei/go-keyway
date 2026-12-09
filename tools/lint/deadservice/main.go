// Command deadservice reports code of the service package that only tests
// use, or nothing at all (make lint runs it).
//
//	go run ./tools/lint/deadservice [packages]   (default ./...)
//
// Rule (docs/agents/extending.md 「生成した操作を外す」): everything declared in the
// non-test files of the package whose path ends in internal/service is used
// by non-test code:
//
//   - every exported method of a <R>Service struct type is called by a
//     handler, a job or cron handler, or another service method;
//   - every other method, every package-level function and type, and every
//     field of a package-level struct type is used (a field is read: setting
//     it in a composite literal or assigning to it does not count).
//
// Why: removing an operation from api/openapi.yaml (because a workflow
// endpoint must replace the generated POST or PUT, so that clients cannot
// bypass its rules) makes the compiler reject the handler method of that
// operation; once that is deleted, the service method it called (Create,
// Update, ...) still compiles, its tests still pass, and nothing says it is
// dead: the unused linter ignores exported methods. A dead Create next to
// a hand-written Lend is exactly the business-rule bypass the removal was
// for, waiting to be wired again. Deleting Create in turn leaves its
// helpers behind: service.<R>Input and its validate() when Update is gone
// too, or the newID field the constructor still sets but nothing reads.
// golangci-lint's unused does not report them while a test still uses
// them (it checks tests too), or at all for exported names and fields that
// are written. This command finishes the chain: it names what is dead, and
// deleting it makes the compiler name its tests.
//
// It loads every package without tests, collects the declarations above,
// and reports those that no non-test file of the module refers to. Each
// report says whether tests use it ("is called only by tests": delete it
// and the tests the compiler then points at) or nothing does ("is not
// called anywhere, not even by tests"); for that wording only, the
// packages are loaded again with their tests and the contract build tag
// (if they do not compile, the report says so instead). Uses
// inside the declaration itself do not count: a method's or function's own
// body (recursion), a type's own declaration and the methods of that type.
// Packages whose last path element ends in "test" (servicetest, the test
// doubles of service) count as tests. Reports are sorted by position; exit
// status 1 if there is one.
//
// Not reported (no false positives on structurally satisfied interfaces):
//   - methods, other than the exported methods of <R>Service, whose name and
//     signature match a method of an interface type of the loaded packages
//     or their imports (NoTx.Run satisfies TxRunner, String, Error, ...);
//   - methods of interface types (repository interfaces are contracts that
//     the repositories satisfy and contracttest checks), embedded fields,
//     fields with a struct tag (read by reflection), and blank names;
//   - anything declared in service.go or job.go, the pieces shared by every
//     generated service (TxRunner, NoTx, Clock, listParams, JobEnqueuer,
//     ...), which stay while no resource uses them.
//
// Not detected: a <R>Service method referred to only through an interface
// (the layers pass concrete *service.<R>Service values, docs/agents/extending.md 「deadservice が数えるもの」, so
// this does not happen in the template); package-level variables and
// constants; uses that are themselves dead (a helper only a dead method
// calls is reported once that method is deleted).
package main

import (
	"cmp"
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"
)

func main() {
	flag.Parse()
	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	problems, err := Check(".", patterns...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deadservice:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "deadservice: %d declaration(s) of the service package that no non-test code uses (docs/agents/extending.md 「生成した操作を外す」)\n", len(problems))
		os.Exit(1)
	}
}

// kind of a checked declaration.
type kind int

const (
	kindServiceMethod kind = iota // exported method of a <R>Service struct
	kindMethod
	kindFunc
	kindType
	kindField
)

// key identifies a declaration across packages loaded separately (objects
// of imported packages are not the declaring package's objects). typ is the
// receiver or holder type of a method or field, empty for a function or a
// type; name is the declared name.
type key struct{ pkg, typ, name string }

type decl struct {
	kind kind
	pos  token.Position
	// own is the syntax whose uses of the declaration do not count (its
	// body, its type spec); ownMethods marks a type, whose methods' uses
	// do not count either.
	own        []ast.Node
	ownMethods bool
}

// namedOf returns the origin of the named type t is or points to.
func namedOf(t types.Type) *types.Named {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return nil
	}
	return n.Origin()
}

func methodKey(fn *types.Func) (key, bool) {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil || fn.Pkg() == nil {
		return key{}, false
	}
	n := namedOf(sig.Recv().Type())
	if n == nil {
		return key{}, false
	}
	return key{fn.Pkg().Path(), n.Obj().Name(), fn.Name()}, true
}

func isServicePkg(path string) bool {
	return path == "internal/service" || strings.HasSuffix(path, "/internal/service")
}

// isTestSupport reports packages that count as tests (servicetest).
func isTestSupport(pkgPath string) bool {
	return strings.HasSuffix(path.Base(pkgPath), "test")
}

// sigString renders the parameter and result types of sig with full
// package paths, so signatures of separately loaded packages compare.
func sigString(sig *types.Signature) string {
	q := func(p *types.Package) string { return p.Path() }
	var b strings.Builder
	tuple := func(t *types.Tuple) {
		b.WriteByte('(')
		for i := range t.Len() {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(types.TypeString(t.At(i).Type(), q))
		}
		b.WriteByte(')')
	}
	tuple(sig.Params())
	if sig.Variadic() {
		b.WriteString("...")
	}
	tuple(sig.Results())
	return b.String()
}

// interfaceMethods collects name+signature of every method of every
// interface type the loaded packages declare, import (transitively) or
// use in an expression (interface literals in assertions).
func interfaceMethods(pkgs []*packages.Package) map[string]bool {
	out := map[string]bool{}
	addIface := func(it *types.Interface) {
		for i := range it.NumMethods() {
			m := it.Method(i)
			out[m.Name()+sigString(m.Type().(*types.Signature))] = true
		}
	}
	seen := map[*types.Package]bool{}
	var walk func(p *types.Package)
	walk = func(p *types.Package) {
		if p == nil || seen[p] {
			return
		}
		seen[p] = true
		for _, name := range p.Scope().Names() {
			if tn, ok := p.Scope().Lookup(name).(*types.TypeName); ok {
				if it, ok := tn.Type().Underlying().(*types.Interface); ok {
					addIface(it)
				}
			}
		}
		for _, imp := range p.Imports() {
			walk(imp)
		}
	}
	for _, p := range pkgs {
		walk(p.Types)
		for _, tv := range p.TypesInfo.Types {
			if tv.Type == nil {
				continue
			}
			if it, ok := tv.Type.Underlying().(*types.Interface); ok {
				addIface(it)
			}
		}
	}
	addIface(types.Universe.Lookup("error").Type().Underlying().(*types.Interface))
	return out
}

// Check loads patterns under dir and returns one message per declaration
// of the service package that no non-test code uses, sorted by position.
func Check(dir string, patterns ...string) ([]string, error) {
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir:  dir,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}
	var loadErrs []string
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			loadErrs = append(loadErrs, e.Error())
		}
	})
	if len(loadErrs) > 0 {
		return nil, fmt.Errorf("the packages do not load (fix the build first):\n%s", strings.Join(loadErrs, "\n"))
	}

	ifaces := interfaceMethods(pkgs)
	declared := map[key]*decl{}
	for _, p := range pkgs {
		if !isServicePkg(p.PkgPath) {
			continue
		}
		collect(p, ifaces, declared)
	}

	used := map[key]bool{}
	for _, p := range pkgs {
		if isTestSupport(p.PkgPath) {
			continue
		}
		for _, f := range p.Syntax {
			markUses(p, f, declared, used)
		}
	}

	unused := map[key]*decl{}
	for k, d := range declared {
		if !used[k] {
			unused[k] = d
		}
	}
	if len(unused) == 0 {
		return nil, nil
	}
	byTests, testsLoad := testUses(dir, patterns, unused)

	type problem struct {
		pos token.Position
		msg string
	}
	var probs []problem
	for k, d := range unused {
		file := d.pos.Filename
		if rel, err := filepath.Rel(absDir(dir), file); err == nil {
			file = filepath.ToSlash(rel)
		}
		u := usedNowhere
		switch {
		case !testsLoad:
			u = usedUnknown
		case byTests[k]:
			u = usedByTests
		}
		probs = append(probs, problem{d.pos, fmt.Sprintf("%s:%d: %s", file, d.pos.Line, message(d.kind, k, u))})
	}
	slices.SortFunc(probs, func(a, b problem) int {
		return cmp.Or(
			cmp.Compare(a.pos.Filename, b.pos.Filename),
			cmp.Compare(a.pos.Line, b.pos.Line),
			cmp.Compare(a.pos.Column, b.pos.Column),
			cmp.Compare(a.msg, b.msg),
		)
	})
	out := make([]string, len(probs))
	for i, pr := range probs {
		out[i] = pr.msg
	}
	return out, nil
}

const removedHint = "If it is left over from an operation removed from api/openapi.yaml, delete it and the tests the compiler then points at; otherwise use it where it is needed (docs/agents/extending.md 「生成した操作を外す」)"

// usage says who uses a reported declaration (no non-test code does).
type usage int

const (
	usedByTests usage = iota // a test (or servicetest) uses it
	usedNowhere              // not even a test uses it
	usedUnknown              // the tests do not load, so it is not known
)

func message(k kind, id key, u usage) string {
	var called, used, read string
	switch u {
	case usedByTests:
		called, used, read = "is called only by tests", "is used only by tests", "is read only by tests"
	case usedNowhere:
		called, used, read = "is not called anywhere, not even by tests", "is not used anywhere, not even by tests", "is never read, not even by tests"
	default:
		called, used, read = "is not called outside tests (the tests do not compile, so whether they call it is unknown)",
			"is not used outside tests (the tests do not compile, so whether they use it is unknown)",
			"is never read outside tests (the tests do not compile, so whether they read it is unknown)"
	}
	switch k {
	case kindServiceMethod:
		return fmt.Sprintf("%s.%s %s: no handler, job, cron or other service method uses it. If its operation was removed from api/openapi.yaml, delete the method and the tests the compiler then points at; otherwise call it where it is needed (docs/agents/extending.md 「生成した操作を外す」)", id.typ, id.name, called)
	case kindMethod:
		return fmt.Sprintf("method %s.%s %s: no non-test code calls it. %s", id.typ, id.name, used, removedHint)
	case kindFunc:
		return fmt.Sprintf("func %s %s: no non-test code calls it. %s", id.name, used, removedHint)
	case kindType:
		return fmt.Sprintf("type %s %s: no non-test code outside its own methods refers to it. %s", id.name, used, removedHint)
	default:
		return fmt.Sprintf("field %s.%s %s (setting it in a constructor or literal does not count). %s", id.typ, id.name, read, removedHint)
	}
}

// testUses loads patterns again with their tests, under the contract build
// tag as well (the contract tests in internal/app call services), and
// returns which of declared the test code uses: the _test.go files and the
// test-support packages (servicetest). It only picks the wording of the
// reports. ok is false when a package does not load with its tests (in the
// middle of removing an operation, a test may still call what was
// deleted); the reports then claim neither.
func testUses(dir string, patterns []string, declared map[key]*decl) (used map[key]bool, ok bool) {
	cfg := &packages.Config{
		Mode:       packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedImports,
		Dir:        dir,
		Tests:      true,
		BuildFlags: []string{"-tags=contract"},
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, false
	}
	ok = true
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if len(p.Errors) > 0 {
			ok = false
		}
	})
	if !ok {
		return nil, false
	}
	used = map[key]bool{}
	for _, p := range pkgs {
		support := isTestSupport(p.PkgPath)
		for _, f := range p.Syntax {
			if support || strings.HasSuffix(p.Fset.Position(f.Pos()).Filename, "_test.go") {
				markUses(p, f, declared, used)
			}
		}
	}
	return used, true
}

// sharedFiles hold the pieces every generated service uses (TxRunner,
// NoTx, Clock, IDGenerator, listParams; JobEnqueuer). They are not checked:
// they stay for the next gen resource while no resource uses them (after
// gen remove-samples).
var sharedFiles = map[string]bool{"service.go": true, "job.go": true}

// collect records the checked declarations of the service package p.
func collect(p *packages.Package, ifaces map[string]bool, declared map[key]*decl) {
	pkg := p.PkgPath
	add := func(k key, kd kind, pos token.Pos, own ...ast.Node) *decl {
		d := &decl{kind: kd, pos: p.Fset.Position(pos), own: own}
		declared[k] = d
		return d
	}
	for _, f := range p.Syntax {
		if sharedFiles[filepath.Base(p.Fset.Position(f.Pos()).Filename)] {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				fn, _ := p.TypesInfo.Defs[d.Name].(*types.Func)
				if fn == nil || d.Name.Name == "_" || d.Body == nil {
					continue
				}
				if d.Recv == nil {
					if d.Name.Name == "init" || d.Name.Name == "main" {
						continue
					}
					add(key{pkg, "", fn.Name()}, kindFunc, d.Pos(), d.Body)
					continue
				}
				k, ok := methodKey(fn)
				if !ok {
					continue
				}
				recv := p.Types.Scope().Lookup(k.typ)
				if recv == nil {
					continue
				}
				_, isStruct := recv.Type().Underlying().(*types.Struct)
				if fn.Exported() && isStruct && strings.HasSuffix(k.typ, "Service") && k.typ != "Service" {
					add(k, kindServiceMethod, d.Pos(), d.Body)
					continue
				}
				if ifaces[fn.Name()+sigString(fn.Type().(*types.Signature))] {
					continue // may satisfy an interface structurally
				}
				add(k, kindMethod, d.Pos(), d.Body)
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, s := range d.Specs {
					ts := s.(*ast.TypeSpec)
					tn, _ := p.TypesInfo.Defs[ts.Name].(*types.TypeName)
					if tn == nil || ts.Name.Name == "_" {
						continue
					}
					td := add(key{pkg, "", tn.Name()}, kindType, ts.Pos(), ts)
					td.ownMethods = true
					st, ok := tn.Type().Underlying().(*types.Struct)
					if !ok || tn.IsAlias() {
						continue
					}
					for i := range st.NumFields() {
						fv := st.Field(i)
						if fv.Embedded() || fv.Name() == "_" || st.Tag(i) != "" {
							continue
						}
						add(key{pkg, tn.Name(), fv.Name()}, kindField, fv.Pos())
					}
				}
			}
		}
	}
}

// fieldHolder returns the key of the field a selection selects: the named
// struct type that declares it directly (after embedded-field steps).
func fieldHolder(sel *types.Selection) (key, bool) {
	t := sel.Recv()
	idx := sel.Index()
	for _, i := range idx[:len(idx)-1] {
		st, ok := derefUnder(t).(*types.Struct)
		if !ok {
			return key{}, false
		}
		t = st.Field(i).Type()
	}
	n := namedOf(t)
	if n == nil || n.Obj().Pkg() == nil {
		return key{}, false
	}
	return key{n.Obj().Pkg().Path(), n.Obj().Name(), sel.Obj().Name()}, true
}

func derefUnder(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	return t.Underlying()
}

// markUses records in used every declaration f uses outside its own syntax.
func markUses(p *packages.Package, f *ast.File, declared map[key]*decl, used map[key]bool) {
	// Selectors that are the whole left-hand side of = or := are writes.
	writes := map[*ast.SelectorExpr]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || (as.Tok != token.ASSIGN && as.Tok != token.DEFINE) {
			return true
		}
		for _, l := range as.Lhs {
			if se, ok := ast.Unparen(l).(*ast.SelectorExpr); ok {
				writes[se] = true
			}
		}
		return true
	})

	var stack []ast.Node
	inside := func(d *decl, k key) bool {
		for _, anc := range stack {
			if slices.Contains(d.own, anc) {
				return true
			}
			if d.ownMethods {
				if fd, ok := anc.(*ast.FuncDecl); ok && fd.Recv != nil && len(fd.Recv.List) > 0 {
					if n := namedOf(p.TypesInfo.TypeOf(fd.Recv.List[0].Type)); n != nil && n.Obj().Pkg() != nil &&
						n.Obj().Pkg().Path() == k.pkg && n.Obj().Name() == k.name {
						return true
					}
				}
			}
		}
		return false
	}
	mark := func(k key) {
		if d, ok := declared[k]; ok && !used[k] && !inside(d, k) {
			used[k] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if sel, ok := p.TypesInfo.Selections[n]; ok && sel.Kind() == types.FieldVal && !writes[n] {
				if k, ok := fieldHolder(sel); ok {
					mark(k)
				}
			}
		case *ast.Ident:
			switch obj := p.TypesInfo.Uses[n].(type) {
			case *types.Func:
				fn := obj.Origin()
				if k, ok := methodKey(fn); ok {
					mark(k)
				} else if fn.Pkg() != nil && fn.Parent() == fn.Pkg().Scope() {
					mark(key{fn.Pkg().Path(), "", fn.Name()})
				}
			case *types.TypeName:
				if obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope() {
					mark(key{obj.Pkg().Path(), "", obj.Name()})
				}
			}
		}
		return true
	})
}

func absDir(dir string) string {
	a, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return a
}
