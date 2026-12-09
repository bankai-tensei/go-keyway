// Package apicheck checks the conventions of api/openapi.yaml and of the
// handlers that serve it which gen resource follows by construction and a
// hand-written endpoint must follow too (docs/agents/extending.md 「手で足すエンドポイント」).
// `go run ./tools/gen check` (part of make lint) runs it.
//
// Every operation belongs to the resource named by the first segment of its
// path (POST /books/{id}/loans belongs to books, singular book):
//
//   - its only tag is that segment (books);
//   - its operationId is a lowercase verb followed by the singular or the
//     plural in Go form, then optionally more words: createBookLoan,
//     listBookLoans, archiveBook, searchBooks;
//   - its strict-server method (the operationId in Go form) has the receiver
//     <Singular>Handler and lives in internal/handler/<singular>.go if it is
//     one of the five CRUD methods gen resource writes, otherwise in
//     internal/handler/<singular>_<topic>.go;
//   - every schema in components.schemas starts with the singular (Go form)
//     of some resource (BookLoanInput belongs to books), apart from the
//     template's shared schemas.
//
// Every schema in components.schemas must also be reachable by $ref from
// paths (directly or through responses, parameters, request bodies and
// other schemas), apart from the shared schemas (and what they reference):
// a schema nothing reaches is a leftover, typically the <R>Input of a
// removed operation (docs/agents/extending.md 「生成した操作を外す」).
//
// The singular is derived with names.Singular, or for a name it cannot
// derive (gen resource --singular) taken from the collection's operations
// that gen resource writes: GET /<plural> list<Plural> and POST /<plural>
// create<Singular>.
//
// /healthz is the template's own operational endpoint and is exempt.
package apicheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
)

// Spec and HandlerDir are where the rules apply, relative to the root.
const (
	Spec       = "api/openapi.yaml"
	HandlerDir = "internal/handler"
	rule       = "docs/agents/extending.md 「手で足すエンドポイント」"
	ruleRemove = "docs/agents/extending.md 「生成した操作を外す」"
)

// Shared are the template's schemas that belong to no resource.
var Shared = []string{"Health", "Problem", "FieldError"}

// exempt are the template's own paths.
var exempt = []string{"/healthz"}

var methods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

var verb = regexp.MustCompile(`^[a-z]+`)

type operation struct {
	method, path, id string
	tags             []string
}

type owner struct {
	plural, singular string // snake_case
}

// Check returns one line per problem, sorted.
func Check(root string) ([]string, error) {
	raw, err := os.ReadFile(filepath.Join(root, Spec))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Paths      map[string]map[string]yaml.Node `yaml:"paths"`
		Components struct {
			Schemas map[string]yaml.Node `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", Spec, err)
	}
	var ops []operation
	for path, item := range doc.Paths {
		for method, node := range item {
			if !slices.Contains(methods, method) {
				continue
			}
			var op struct {
				OperationID string   `yaml:"operationId"`
				Tags        []string `yaml:"tags"`
			}
			if err := node.Decode(&op); err != nil {
				return nil, fmt.Errorf("%s: %s %s: %w", Spec, strings.ToUpper(method), path, err)
			}
			ops = append(ops, operation{method: strings.ToUpper(method), path: path, id: op.OperationID, tags: op.Tags})
		}
	}
	handlers, err := handlerMethods(filepath.Join(root, HandlerDir))
	if err != nil {
		return nil, err
	}

	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...)+" ("+rule+")")
	}
	owners := map[string]owner{}
	ownerOf := func(path string) (owner, bool) {
		seg := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2)[0]
		if o, ok := owners[seg]; ok {
			return o, true
		}
		o := owner{plural: seg}
		if s, ok := names.Singular(seg); ok {
			o.singular = s
		} else {
			// gen resource --singular: the collection has list<Plural> and
			// create<Singular>.
			var list bool
			var create string
			for _, op := range ops {
				switch {
				case op.path != "/"+seg:
				case op.method == "GET" && op.id == "list"+names.Go(seg):
					list = true
				case op.method == "POST" && strings.HasPrefix(op.id, "create"):
					create = snake(strings.TrimPrefix(op.id, "create"))
				}
			}
			if !list || create == "" {
				return owner{}, false
			}
			o.singular = create
		}
		owners[seg] = o
		return o, true
	}

	for _, op := range ops {
		if slices.Contains(exempt, op.path) {
			continue
		}
		where := fmt.Sprintf("%s: %s %s", Spec, op.method, op.path)
		o, ok := ownerOf(op.path)
		if !ok {
			add("%s: the first path segment %q is not a plural snake_case resource name whose singular can be derived; the path must start with the owning resource (/<plural>/…)", where, strings.SplitN(strings.TrimPrefix(op.path, "/"), "/", 2)[0])
			continue
		}
		sing, plur := names.Go(o.singular), names.Go(o.plural)
		if len(op.tags) != 1 || op.tags[0] != o.plural {
			add("%s: tags must be exactly [%s] (the resource named by the first path segment owns the operation), not %v", where, o.plural, op.tags)
		}
		v := verb.FindString(op.id)
		rest := strings.TrimPrefix(op.id, v)
		if v == "" || !startsWord(rest, sing) && !startsWord(rest, plur) {
			add("%s: operationId %q must be a lowercase verb, then %s (or %s for a collection), then optional words, e.g. create%s%s or list%s", where, op.id, sing, plur, sing, "Loan", plur)
			continue
		}
		m, ok := handlers[names.Go(snake(op.id))] // oapi-codegen's method name: initialisms upper-cased
		if !ok {
			continue // the build reports a missing strict-server method
		}
		if m.receiver != sing+"Handler" {
			add("%s: the handler method %s is on %s (%s); it belongs on %sHandler", where, m.name, m.receiver, m.file, sing)
		}
		generated := []string{"List" + plur, "Create" + sing, "Get" + sing, "Update" + sing, "Delete" + sing}
		base := o.singular + ".go"
		switch {
		case slices.Contains(generated, m.name) && m.file != base:
			add("%s: %s is a CRUD method gen resource writes; it stays in %s/%s, not %s", where, m.name, HandlerDir, base, m.file)
		case !slices.Contains(generated, m.name) && !strings.HasPrefix(m.file, o.singular+"_"):
			add("%s: the hand-written handler method %s is in %s; put it in %s/%s_<topic>.go (the generated %s holds only the CRUD methods)", where, m.name, m.file, HandlerDir, o.singular, base)
		}
	}

	var singulars []string
	for _, o := range owners {
		singulars = append(singulars, names.Go(o.singular))
	}
	for name := range doc.Components.Schemas {
		if slices.Contains(Shared, name) || slices.ContainsFunc(singulars, func(s string) bool { return startsWord(name, s) }) {
			continue
		}
		add("%s: components.schemas.%s does not start with the singular of a resource (%s); name schemas <Singular><Words> after the resource whose operations use them, e.g. BookLoanInput", Spec, name, strings.Join(sortedCopy(singulars), ", "))
	}
	var specDoc yaml.Node
	if err := yaml.Unmarshal(raw, &specDoc); err != nil {
		return nil, fmt.Errorf("%s: %w", Spec, err)
	}
	for _, name := range unreferencedSchemas(&specDoc) {
		problems = append(problems, fmt.Sprintf("%s: components.schemas.%s is not used by any operation (no $ref reaches it from paths, directly or through other components); "+
			"delete it: it is typically left over from an operation that was removed (%s)", Spec, name, ruleRemove))
	}
	sort.Strings(problems)
	return problems, nil
}

// unreferencedSchemas returns the names of components.schemas that no $ref
// reaches from paths (directly or through other components: responses,
// parameters, request bodies, schemas), sorted. The Shared schemas are
// roots too: the server writes Problem for any error, whatever the spec
// references.
func unreferencedSchemas(doc *yaml.Node) []string {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 {
		doc = doc.Content[0]
	}
	components := mapValue(doc, "components")
	reached := map[string]bool{} // "<kind>/<name>", e.g. "schemas/Note"
	var walk func(n *yaml.Node)
	visit := func(ref string) {
		key, ok := strings.CutPrefix(ref, "#/components/")
		if !ok || reached[key] {
			return
		}
		reached[key] = true
		kind, name, ok := strings.Cut(key, "/")
		if !ok {
			return
		}
		if target := mapValue(mapValue(components, kind), name); target != nil {
			walk(target)
		}
	}
	walk = func(n *yaml.Node) {
		if n == nil {
			return
		}
		if n.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == "$ref" && n.Content[i+1].Kind == yaml.ScalarNode {
					visit(n.Content[i+1].Value)
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(mapValue(doc, "paths"))
	for _, name := range Shared {
		visit("#/components/schemas/" + name)
	}
	var out []string
	schemas := mapValue(components, "schemas")
	if schemas == nil || schemas.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(schemas.Content); i += 2 {
		if name := schemas.Content[i].Value; !reached["schemas/"+name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// mapValue returns the value of key in the mapping node m, or nil.
func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// startsWord reports whether s is word followed by nothing or an upper-case
// letter or digit (BookLoan starts with Book; Booking does not).
func startsWord(s, word string) bool {
	if !strings.HasPrefix(s, word) {
		return false
	}
	r := s[len(word):]
	return r == "" || (r[0] >= 'A' && r[0] <= 'Z') || (r[0] >= '0' && r[0] <= '9')
}

// snake turns a Go name of names.Go back into snake_case (BookLoan →
// book_loan, APIKey → api_key).
func snake(goName string) string {
	upper := names.Initialisms()
	for i := range upper {
		upper[i] = strings.ToUpper(upper[i])
	}
	sort.Slice(upper, func(a, b int) bool { return len(upper[a]) > len(upper[b]) }) // HTTPS before HTTP
	var words []string
	for i := 0; i < len(goName); {
		j := i + 1
		for _, in := range upper {
			if strings.HasPrefix(goName[i:], in) && (len(goName) == i+len(in) || !isLower(goName[i+len(in)])) {
				j = i + len(in)
				break
			}
		}
		if j == i+1 {
			for j < len(goName) && (isLower(goName[j]) || (goName[j] >= '0' && goName[j] <= '9')) {
				j++
			}
		}
		words = append(words, strings.ToLower(goName[i:j]))
		i = j
	}
	return strings.Join(words, "_")
}

func isLower(b byte) bool { return b >= 'a' && b <= 'z' }

func sortedCopy(s []string) []string {
	s = slices.Clone(s)
	sort.Strings(s)
	return s
}

type method struct {
	name, receiver, file string
}

// handlerMethods returns the methods declared in the non-test files of dir
// (not its subdirectories job and cron), by name.
func handlerMethods(dir string) (map[string]method, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]method{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
				continue
			}
			t := fn.Recv.List[0].Type
			if star, ok := t.(*ast.StarExpr); ok {
				t = star.X
			}
			id, ok := t.(*ast.Ident)
			if !ok {
				continue
			}
			out[fn.Name.Name] = method{name: fn.Name.Name, receiver: id.Name, file: e.Name()}
		}
	}
	return out, nil
}
