package jobcron

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Leftovers returns one problem per scaffold TODO that outlived its stub
// (`go run ./tools/gen check`, part of make lint).
//
// gen job and gen cron write `TODO(gen job)` / `TODO(gen cron)` comments
// into the payload, the stub handler and the scaffold test. They are
// allowed while the handler is still the stub, i.e. while
// internal/handler/<kind>/<name>.go still refers to ErrNotImplemented (so
// a freshly generated scaffold passes make lint). Once the handler no
// longer does, every TODO of that job or cron is a leftover, as is a TODO
// in a file that belongs to no job or cron (copied elsewhere, or whose
// handler was deleted). Only internal/ is scanned (the templates in
// tools/gen contain the marker on purpose).
func Leftovers(root string) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		lines, err := todoLines(path)
		if err != nil {
			return err
		}
		for kind, ls := range lines {
			if len(ls) == 0 {
				continue
			}
			msg, err := leftover(root, kind, rel)
			if err != nil {
				return err
			}
			if msg == "" {
				continue
			}
			for _, l := range ls {
				problems = append(problems, fmt.Sprintf("%s:%d: TODO(gen %s) left over: %s", rel, l, kind, msg))
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(problems)
	return problems, nil
}

// todoLines returns the line numbers of each kind's TODO marker in file.
func todoLines(file string) (map[Kind][]int, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[Kind][]int{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		for _, k := range []Kind{KindJob, KindCron} {
			if strings.Contains(sc.Text(), "TODO(gen "+string(k)+")") {
				out[k] = append(out[k], n)
			}
		}
	}
	return out, sc.Err()
}

// leftover explains why a TODO of kind in rel is a leftover, or returns ""
// if the scaffold it belongs to is still the stub.
func leftover(root string, kind Kind, rel string) (string, error) {
	name, ok := scaffoldName(kind, rel)
	if !ok {
		return fmt.Sprintf("%s is not a file of a gen %s scaffold (%s), so nothing will ever resolve this TODO. Delete it (docs/agents/jobs-cron.md 「ジョブを生成したら」)",
			rel, kind, strings.Join(Files(kind, "<name>"), ", ")), nil
	}
	handler := "internal/handler/" + string(kind) + "/" + name + ".go"
	stub, err := isStub(filepath.Join(root, filepath.FromSlash(handler)))
	if os.IsNotExist(err) {
		return fmt.Sprintf("the %s %q has no handler %s any more. Delete the TODO (or the file) (docs/agents/jobs-cron.md 「ジョブを生成したら」)", kind, name, handler), nil
	}
	if err != nil {
		return "", err
	}
	if stub {
		return "", nil
	}
	return fmt.Sprintf("the handler %s no longer returns %s.ErrNotImplemented, so the scaffold is implemented. Do what the TODO says if it is not done yet, then delete the comment (docs/agents/jobs-cron.md 「ジョブを生成したら」)", handler, kind), nil
}

// scaffoldName returns the job or cron name whose scaffold file rel is.
func scaffoldName(kind Kind, rel string) (string, bool) {
	base := strings.TrimSuffix(filepath.Base(rel), ".go")
	var name string
	switch dir := filepath.ToSlash(filepath.Dir(rel)); {
	case dir == "internal/handler/"+string(kind):
		name = base
	case dir == DomainDir && kind == KindJob:
		name = strings.TrimPrefix(base, "job_")
	case dir == "internal/app":
		name = strings.TrimSuffix(strings.TrimPrefix(base, string(kind)+"_"), "_test")
	default:
		return "", false
	}
	if name == "" || !slices.Contains(Files(kind, name), rel) {
		return "", false
	}
	return name, true
}

// isStub reports whether the Go file refers to ErrNotImplemented in code
// (not in a comment).
func isStub(file string) (bool, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return false, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == "ErrNotImplemented" {
			found = true
		}
		return !found
	})
	return found, nil
}
