// Package modrename is `gen rename-module`: it replaces the module path
// (the one in go.mod) with another everywhere in the tree, so that an
// application started from the template has its own import paths. It is
// the supported way to rename; `git grep | sed` leaves the checksums of
// the samples stale and the GitHub URLs broken.
//
// Like the generators it validates everything first and writes only if
// every check passes (tools/gen/internal/plan): the new path must be a
// valid module path (golang.org/x/mod/module.CheckPath) that does not
// overlap a dependency, and the tree must build before the rename. It then
// rewrites, in every file git sees (tracked or untracked but not ignored):
//
//   - every occurrence of the module path that stands alone as a path
//     (go.mod, infra/go.mod and tools/tools.mod, imports, the generators'
//     templates, .golangci.yml, string constants, documentation), and the
//     path of a file that contains it;
//   - not the template's GitHub URLs (the module path right after "://"),
//     unless the new path is itself github.com/<owner>/<repo>: only then
//     do the README badges, SECURITY.md and the issue template have an
//     obvious new address. Otherwise they keep pointing at the template,
//     and the command lists them for the user to edit;
//   - samples.sum and docs/examples, through samples.Rewritten, so that
//     gen remove-samples still recognises the untouched samples.
//
// Go files are gofmt'ed (a longer or shorter path can realign a block).
// Then it runs make generate, go build, go vet (with the contract tag, and
// infra/); if one fails, every change is rolled back.
package modrename

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/samples"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// ModFiles are the go.mod files of the repository's three modules.
var ModFiles = []string{"go.mod", "infra/go.mod", "tools/tools.mod"}

// ErrSame means the module path already is the requested one.
var ErrSame = errors.New("the module path already is")

// Options control Run.
type Options struct {
	DryRun         bool
	Stdout, Stderr io.Writer
}

// Result is a validated rename: the plan and what to tell the user.
type Result struct {
	Old, New string
	Plan     *plan.Plan
	// URLs lists "<file>:<line>" of the template's repository URLs that
	// were left alone (the new path is not github.com/<owner>/<repo>), or
	// that were rewritten (it is), as URLsRewritten says.
	URLs          []string
	URLsRewritten bool
}

// Run renames the module of the tree under root to newPath (or prints the
// plan).
func Run(ctx context.Context, root, newPath string, opt Options) error {
	res, err := Build(root, newPath)
	if errors.Is(err, ErrSame) {
		_, _ = fmt.Fprintf(opt.Stdout, "gen rename-module: %v; nothing to do\n", err)
		return nil
	}
	if err != nil {
		return err
	}
	if opt.DryRun {
		res.Plan.Print(opt.Stdout)
		printURLs(opt.Stdout, res)
		_, _ = fmt.Fprintln(opt.Stdout, "dry run: nothing was written")
		return nil
	}
	// The tree must build before anything is written, so a failure
	// afterwards is the rename's (and is rolled back) rather than an old one.
	build := exec.CommandContext(ctx, "go", "build", "./...")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("nothing was renamed: the tree does not build before the rename (go build ./...):\n%s\n"+
			"Fix it first, then run gen rename-module again (a failure after the rename is then the rename's, and it is rolled back)", out)
	}
	if err := res.Plan.Apply(ctx, root, plan.Options{RunThen: true, Stdout: opt.Stdout, Stderr: opt.Stderr}); err != nil {
		return err
	}
	for _, c := range res.Plan.Creates {
		_, _ = fmt.Fprintln(opt.Stdout, "created ", c.Path)
	}
	for _, m := range res.Plan.Modifies {
		_, _ = fmt.Fprintln(opt.Stdout, "modified", m.Path)
	}
	for _, d := range res.Plan.Deletes {
		_, _ = fmt.Fprintln(opt.Stdout, "deleted ", d)
	}
	_, _ = fmt.Fprintf(opt.Stdout, "gen rename-module: done; the module is %s (was %s), and the repository builds.\n", res.New, res.Old)
	printURLs(opt.Stdout, res)
	_, _ = fmt.Fprintf(opt.Stdout, `Next:
  git add -A && git commit -m "Rename the module to %s"
  cp .env.example .env   # own COMPOSE_PROJECT_NAME and ports per checkout
  make ci
(docs/agents/template.md 「モジュールパスを変える」)
`, res.New)
	return nil
}

func printURLs(w io.Writer, res *Result) {
	if len(res.URLs) == 0 {
		return
	}
	if res.URLsRewritten {
		_, _ = fmt.Fprintf(w, "The template's GitHub URLs now point at https://%s (check that this is your repository):\n", res.New)
	} else {
		_, _ = fmt.Fprintf(w, "Left alone: these URLs point at the template's repository https://%s, and %s is not a github.com/<owner>/<repo> path to point them at instead. Edit them for your repository (or delete them):\n", res.Old, res.New)
	}
	for _, u := range res.URLs {
		_, _ = fmt.Fprintln(w, "  "+u)
	}
}

// Build validates the rename of the tree under root to newPath and returns
// the plan, an error wrapping ErrSame, or an error listing every problem
// (nothing is written in any case).
func Build(root, newPath string) (*Result, error) {
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return nil, err
	}
	oldPath := modfile.ModulePath(goMod)
	if oldPath == "" {
		return nil, errors.New("go.mod has no module line")
	}
	if newPath == oldPath {
		return nil, fmt.Errorf("%w %s", ErrSame, newPath)
	}
	if problems := checkPath(root, oldPath, newPath); len(problems) > 0 {
		return nil, fmt.Errorf("nothing was renamed: %s cannot be the module path:\n  %s", newPath, strings.Join(problems, "\n  "))
	}

	files, err := scratch.Files(root)
	if err != nil {
		return nil, err
	}
	githubNew := isGitHubRepo(newPath) && isGitHubRepo(oldPath)
	res := &Result{Old: oldPath, New: newPath, URLsRewritten: githubNew}
	before, after := map[string][]byte{}, map[string][]byte{}
	counts := map[string]int{}   // file → occurrences replaced
	moves := map[string]string{} // old file path → new
	var problems []string
	for _, f := range files {
		full := filepath.Join(root, filepath.FromSlash(f))
		st, err := os.Lstat(full)
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			continue // a symlink (e.g. a linked node_modules) is not ours to rewrite
		}
		if to, n, _ := Replace(f, oldPath, newPath, false); n > 0 {
			moves[f] = to
		}
		src, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		if isBinary(src) {
			continue
		}
		out, n, urls := Replace(string(src), oldPath, newPath, githubNew)
		for _, l := range slices.Compact(urls) {
			res.URLs = append(res.URLs, fmt.Sprintf("%s:%d", f, l))
		}
		if n == 0 {
			continue
		}
		b := []byte(out)
		if path.Ext(f) == ".go" {
			if b, err = gofile.Gofmt(f, b); err != nil {
				problems = append(problems, fmt.Sprintf("%s does not parse after the rename: %v", f, err))
				continue
			}
		}
		before[f], after[f], counts[f] = src, b, n
	}
	if got := modfile.ModulePath(after["go.mod"]); got != newPath {
		problems = append(problems, fmt.Sprintf("go.mod: the module line would be %q after the rename, want %q", got, newPath))
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("nothing was renamed:\n  %s", strings.Join(problems, "\n  "))
	}

	// Keep the samples recognisable to gen remove-samples.
	sum, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(samples.SumFile)))
	switch {
	case errors.Is(err, os.ErrNotExist): // the samples package is gone: nothing to keep
	case err != nil:
		return nil, err
	default:
		extra, err := samples.Rewritten(sum, before, after, func(f string) ([]byte, error) {
			return os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		})
		if err != nil {
			return nil, err
		}
		for f, b := range extra {
			if _, ok := before[f]; !ok {
				if before[f], err = os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err != nil {
					return nil, err
				}
			}
			after[f] = b
		}
	}

	p := &plan.Plan{
		Title: fmt.Sprintf("rename-module %s → %s", oldPath, newPath),
		Then: [][]string{
			{"make", "generate"},
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./internal/..."},
		},
		Snapshot: []string{"internal/gen", "infra/tables_gen.go"},
		FailHint: "The renamed tree does not build (the output names the file). If that file refers to the module path " +
			"in a form gen rename-module does not rewrite, change it on the unrenamed tree (or report it), then run gen rename-module again",
	}
	if _, err := os.Stat(filepath.Join(root, "infra", "go.mod")); err == nil {
		p.Then = append(p.Then, []string{"go", "-C", "infra", "vet", "./..."})
	}
	for _, f := range slices.Sorted(maps.Keys(after)) {
		if to, ok := moves[f]; ok {
			p.Creates = append(p.Creates, plan.Create{Path: to, Content: after[f]})
			p.Deletes = append(p.Deletes, f)
			continue
		}
		p.Modifies = append(p.Modifies, plan.Modify{Path: f, Content: after[f], Changes: describe(f, counts[f])})
	}
	for f, to := range moves {
		if _, ok := after[f]; !ok { // moved, content unchanged
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
			if err != nil {
				return nil, err
			}
			p.Creates = append(p.Creates, plan.Create{Path: to, Content: b})
			p.Deletes = append(p.Deletes, f)
		}
	}
	slices.SortFunc(p.Creates, func(a, b plan.Create) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(p.Deletes)
	if err := p.CheckAbsent(root); err != nil {
		return nil, fmt.Errorf("nothing was renamed: a file named after the module path cannot be moved: %w", err)
	}
	res.Plan = p
	return res, nil
}

// describe is the --dry-run line of one modified file.
func describe(f string, n int) []string {
	switch {
	case n > 0:
		return []string{fmt.Sprintf("replace the module path (%d)", n)}
	case f == samples.SumFile || strings.HasPrefix(f, samples.ExamplesDir+"/"):
		return []string{"keep in step with the renamed samples"}
	default:
		return []string{"gofmt"}
	}
}

// checkPath returns the problems of newPath as the module path.
func checkPath(root, oldPath, newPath string) []string {
	var problems []string
	if err := module.CheckPath(newPath); err != nil {
		problems = append(problems, err.Error()+
			" (a module path is like example.com/team/app or github.com/<owner>/<repo>: lower-case domain with a dot first, so goimports groups its packages apart from the standard library)")
	}
	// goimports (local-prefixes) and depguard (pkg) match import paths by
	// string prefix: a dependency that starts with the new path would be
	// taken for the application's own package. A dependency above the new
	// path would make the application's import paths ambiguous.
	var deps []string
	for _, mf := range ModFiles {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(mf)))
		if err != nil {
			continue
		}
		f, err := modfile.ParseLax(mf, b, nil)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", mf, err))
			continue
		}
		for _, r := range f.Require {
			if p := r.Mod.Path; !slices.Contains(deps, p) && p != oldPath && !strings.HasPrefix(p, oldPath+"/") {
				deps = append(deps, p)
			}
		}
	}
	slices.Sort(deps)
	for _, d := range deps {
		switch {
		case d == newPath:
			problems = append(problems, fmt.Sprintf("it is the path of the dependency %s", d))
		case strings.HasPrefix(d, newPath):
			problems = append(problems, fmt.Sprintf("the dependency %s starts with it (goimports and depguard, which match by prefix, would take it for your own package)", d))
		case strings.HasPrefix(newPath, d+"/"):
			problems = append(problems, fmt.Sprintf("it is under the dependency %s (import paths would be ambiguous)", d))
		}
	}
	return problems
}

// isGitHubRepo reports whether p is exactly github.com/<owner>/<repo>, the
// form whose web address is https://<p>.
func isGitHubRepo(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) == 3 && parts[0] == "github.com"
}

// Replace replaces every occurrence of oldPath in s that stands alone as a
// path with newPath. It stands alone when the bytes around it are not part
// of a path element: xgithub.com/... and .../go-keyway2 do not match,
// .../go-keyway/internal and testdata/src/github.com/... do. An occurrence
// right after "://" is a URL of the repository: it is replaced only if
// urls is true, and its line (1-based) is returned either way.
func Replace(s, oldPath, newPath string, urls bool) (out string, n int, urlLines []int) {
	var b strings.Builder
	written := 0 // s[:written] is in b
	for from := 0; ; {
		i := strings.Index(s[from:], oldPath)
		if i < 0 {
			break
		}
		i += from
		end := i + len(oldPath)
		from = end
		if (end < len(s) && isElemByte(s[end])) || (i > 0 && isElemByte(s[i-1])) {
			continue
		}
		if strings.HasSuffix(s[:i], "://") {
			urlLines = append(urlLines, 1+strings.Count(s[:i], "\n"))
			if !urls {
				continue
			}
		}
		b.WriteString(s[written:i])
		b.WriteString(newPath)
		written = end
		n++
	}
	b.WriteString(s[written:])
	return b.String(), n, urlLines
}

// isElemByte reports whether c can be part of a module path element.
func isElemByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-._~", c) >= 0
}

// isBinary reports whether b looks like a binary file (a NUL byte early on).
func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0
}
