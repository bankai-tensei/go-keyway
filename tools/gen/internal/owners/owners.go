// Package owners decides which resource a hand-written file belongs to, by
// the naming rule of docs/agents/extending.md 「リソースの手書きの拡張」: a file
// <name>_<topic> (or <name>) next to the resource's own files belongs to
// the resource whose singular or plural <name> is, and when several match,
// to the one with the LONGEST name (note_tag_x.go belongs to note_tags,
// not to notes).
//
// gen resource uses it to refuse a resource whose name would take over
// another resource's extension files, gen job / gen cron to refuse a
// name whose files a resource owns, and gen check (make lint) to report a
// file whose name puts it in one resource while it declares methods of
// another's types.
package owners

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
)

// Resource is an existing resource's names.
type Resource struct {
	Singular string // loan_notice
	Plural   string // loan_notices ("" if it could not be determined)
	Go       string // LoanNotice
}

// Names returns the singular and the plural (when known).
func (r Resource) Names() []string {
	if r.Plural == "" {
		return []string{r.Singular}
	}
	return []string{r.Singular, r.Plural}
}

// HarnessDir holds one <singular>.go per resource, declaring
// func <Go>Harness: the one file every resource (generated or hand-written
// to the same shape) has.
const HarnessDir = "internal/repository/contracttest"

var harnessFunc = regexp.MustCompile(`^([A-Z][A-Za-z0-9]*)Harness$`)

// servesRE finds the plural in the handler's doc comment
// ("// NoteHandler serves /notes.").
var servesRE = regexp.MustCompile(`(?m)^// [A-Z][A-Za-z0-9]*Handler serves /([a-z0-9_]+)\.`)

// Existing returns the resources of the tree: one per contracttest file
// that declares a func <Go>Harness. The plural is read from the handler's
// doc comment, else derived from the singular.
func Existing(root string) ([]Resource, error) {
	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(HarnessDir), "*.go"))
	if err != nil {
		return nil, err
	}
	var out []Resource
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		singular := strings.TrimSuffix(filepath.Base(f), ".go")
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil {
				continue
			}
			m := harnessFunc.FindStringSubmatch(fd.Name.Name)
			if m == nil {
				continue
			}
			r := Resource{Singular: singular, Go: m[1]}
			if src, err := os.ReadFile(filepath.Join(root, "internal", "handler", singular+".go")); err == nil {
				if pm := servesRE.FindSubmatch(src); pm != nil {
					r.Plural = string(pm[1])
				}
			}
			if r.Plural == "" {
				r.Plural, _ = names.Plural(singular)
			}
			out = append(out, r)
			break
		}
	}
	return out, nil
}

// Owner returns the resource that a file with base name base (no
// directory, no extension, no _test suffix) belongs to, and the name that
// matched.
func Owner(base string, rs []Resource) (Resource, string, bool) {
	var best Resource
	match := ""
	for _, r := range rs {
		for _, n := range r.Names() {
			if (base == n || strings.HasPrefix(base, n+"_")) && len(n) > len(match) {
				best, match = r, n
			}
		}
	}
	return best, match, match != ""
}

// Base strips the directory, the extension and a _test suffix.
func Base(rel string) string {
	return strings.TrimSuffix(strings.TrimSuffix(path.Base(rel), path.Ext(rel)), "_test")
}

// dirs are where resource files and their extensions live, with the file
// pattern of each.
var dirs = []string{
	"internal/domain/*.go",
	"internal/service/*.go",
	"internal/service/servicetest/*.go",
	"internal/handler/*.go",
	"internal/repository/pg/*.go",
	"internal/repository/dynamo/*.go",
	"internal/repository/contracttest/*.go",
	"internal/app/*_test.go",
	"db/queries/*.sql",
}

// Files returns every file (slash paths relative to root) in the
// directories where resource files and extensions live.
func Files(root string) ([]string, error) {
	var out []string
	for _, g := range dirs {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(g)))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			rel, err := filepath.Rel(root, m)
			if err != nil {
				return nil, err
			}
			out = append(out, filepath.ToSlash(rel))
		}
	}
	slices.Sort(out)
	return out, nil
}

// typeSuffixes are the per-resource types whose methods only that
// resource's files declare.
var typeSuffixes = []string{"Service", "Repository", "Handler"}

// Misplaced returns one problem per Go file whose name puts it in one
// resource while it declares methods of another resource's
// <R>Service / <R>Repository / <R>Handler (gen check, make lint). Example:
// with resources loans and loan_notices, a loans extension with topic
// "notice" (internal/service/loan_notice_x.go declaring methods of
// LoanService) belongs to loan_notices by name.
func Misplaced(root string) ([]string, error) {
	rs, err := Existing(root)
	if err != nil {
		return nil, err
	}
	byType := map[string]Resource{}
	for _, r := range rs {
		for _, s := range typeSuffixes {
			byType[r.Go+s] = r
		}
	}
	files, err := Files(root)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, rel := range files {
		if !strings.HasSuffix(rel, ".go") {
			continue
		}
		owner, match, ok := Owner(Base(rel), rs)
		if !ok {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, filepath.FromSlash(rel)), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) == 0 {
				continue
			}
			t := recvName(fd.Recv.List[0].Type)
			other, isResourceType := byType[t]
			if !isResourceType || other.Singular == owner.Singular || seen[t] {
				continue
			}
			seen[t] = true
			problems = append(problems, fmt.Sprintf(
				"%s: declares methods of %s (resource %s), but its name puts it in resource %s (a file belongs to the resource with the longest matching name, %q; docs/agents/extending.md 「リソースの手書きの拡張」). Rename it %s_<topic>%s with a topic that does not make it start with %q",
				rel, t, other.Plural, owner.Plural, match, other.Singular, path.Ext(rel), match+"_"))
		}
	}
	return problems, nil
}

func recvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvName(t.X)
	}
	return ""
}

// Captured returns one problem per existing file that a new resource named
// singular/plural would take from the resource that owns it today (its
// name starts with the new, longer name). ownFiles are the new resource's
// own files: an existing file at one of those paths is reported as a
// collision with the extension it is.
func Captured(root, singular, plural string, ownFiles []string) ([]string, error) {
	rs, err := Existing(root)
	if err != nil {
		return nil, err
	}
	rs = slices.DeleteFunc(rs, func(r Resource) bool { return r.Singular == singular })
	files, err := Files(root)
	if err != nil {
		return nil, err
	}
	newR := Resource{Singular: singular, Plural: plural}
	var problems []string
	for _, rel := range files {
		base := Base(rel)
		owner, match, ok := Owner(base, rs)
		if !ok {
			continue
		}
		_, newMatch, mine := Owner(base, []Resource{newR})
		if !mine || len(newMatch) <= len(match) {
			continue
		}
		topic := strings.TrimPrefix(strings.TrimPrefix(base, match), "_")
		if slices.Contains(ownFiles, rel) {
			problems = append(problems, fmt.Sprintf(
				"%s already exists as a hand-written extension of resource %s (topic %q), and resource %s needs this name for its own file. Rename the extension first (%s_<topic> with a topic that does not start with %q), or choose another resource name (docs/agents/extending.md 「リソースの手書きの拡張」)",
				rel, owner.Plural, topic, plural, match, strings.TrimPrefix(newMatch, match+"_")))
			continue
		}
		problems = append(problems, fmt.Sprintf(
			"%s is a hand-written extension of resource %s (topic %q) today, but resource %s would take it over: a file belongs to the resource with the longest matching name (docs/agents/extending.md 「リソースの手書きの拡張」). Rename it first (%s_<topic> with a topic that does not start with %q), or choose another resource name",
			rel, owner.Plural, topic, plural, match, strings.TrimPrefix(newMatch, match+"_")))
	}
	return problems, nil
}
