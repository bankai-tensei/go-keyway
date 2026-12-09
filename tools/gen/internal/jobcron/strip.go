package jobcron

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
)

// handlerDirs are where job and cron handlers live, one <name>.go each.
var handlerDirs = map[Kind]string{KindJob: "internal/handler/job", KindCron: "internal/handler/cron"}

// Owned returns the jobs and crons whose handler takes the service
// *service.<serviceGo>Service (the --service they were generated with), in
// file name order, jobs first. This is how a job or cron belongs to a
// resource: tools/gen/roundtrip strips them with it.
func Owned(root, serviceGo string) ([]Spec, error) {
	var out []Spec
	for _, kind := range []Kind{KindJob, KindCron} {
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(handlerDirs[kind]), "*.go"))
		if err != nil {
			return nil, err
		}
		slices.Sort(files)
		for _, file := range files {
			name := strings.TrimSuffix(filepath.Base(file), ".go")
			if strings.HasSuffix(name, "_test") || !names.IsSnake(name) {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != names.Go(name) || len(fn.Type.Params.List) == 0 {
					continue
				}
				if takesService(fn.Type.Params.List[0].Type, serviceGo) {
					out = append(out, Spec{Kind: kind, Name: name})
				}
			}
		}
	}
	return out, nil
}

// takesService reports whether typ is *service.<serviceGo>Service.
func takesService(typ ast.Expr, serviceGo string) bool {
	star, ok := typ.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "service" && sel.Sel.Name == serviceGo+"Service"
}

// Strip removes the job or cron named name from the tree under root: its
// files and, in the marker files, every code line that registers it or
// declares its queue or schedule (in any spelling: another schedule or
// service). It is the inverse of `gen job` / `gen cron` for
// tools/gen/roundtrip. Like resource.Strip it works from the name, not from
// the generator's output, so anything the generator would spell
// differently is left behind and shows up in the comparison.
func Strip(root string, kind Kind, name string) error {
	var errs []error
	for _, f := range Files(kind, name) {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(f))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	t := &Task{Kind: kind, Name: name, Go: names.Go(name)}
	for file, re := range t.registered() {
		errs = append(errs, dropLines(root, file, re))
	}
	return errors.Join(errs...)
}

// dropLines removes the code lines of file that match re and reformats it.
func dropLines(root, file string, re *regexp.Regexp) error {
	path := filepath.Join(root, filepath.FromSlash(file))
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var keep []string
	for l := range strings.SplitSeq(string(src), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "//") || !re.MatchString(l) {
			keep = append(keep, l)
		}
	}
	out, err := gofile.Gofmt(file, []byte(strings.Join(keep, "\n")))
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}
