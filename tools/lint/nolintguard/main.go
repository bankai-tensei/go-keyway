// Command nolintguard fails on //nolint directives that would switch off a
// rule this repository relies on. It runs in `make lint`:
//
//	go run ./tools/lint/nolintguard .
//
// A directive is rejected when it
//
//   - names no linter (//nolint, //nolint // why): it silences everything
//     on the line, layer rules included;
//   - names depguard or forbidigo: these carry the layer and API rules of
//     AGENTS.md, and their legitimate exceptions live in .golangci.yml
//     (proven by tools/lint/selftest), not next to the code;
//   - names nolintlint: it would switch off the check that directives are
//     specific and explained;
//   - names one of the custom analyzers run by tools/lint/keywaylint: they
//     have no suppression comment at all (a //nolint for them does nothing
//     and only suggests that it does).
//
// Every other linter may be silenced with //nolint:<linter> // <reason>
// (nolintlint requires both parts in the files golangci-lint checks).
// All .go files are checked, infra/ and generated code included; the
// directive is found with go/parser, so text inside string literals is
// ignored.
package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/lint/allfields"
	"github.com/bankai-tensei/go-keyway/tools/lint/conflictreason"
	"github.com/bankai-tensei/go-keyway/tools/lint/jobpayload"
	"github.com/bankai-tensei/go-keyway/tools/lint/pgaccess"
	"github.com/bankai-tensei/go-keyway/tools/lint/txctx"
	"github.com/bankai-tensei/go-keyway/tools/lint/txenqueue"
)

// protected are the linters no directive may name. The custom analyzers
// are taken from their packages, so a renamed analyzer stays covered; add a
// new analyzer here when you add it to keywaylint.
var protected = []string{
	"depguard", "forbidigo", "nolintlint", "keywaylint",
	txenqueue.Analyzer.Name, txctx.Analyzer.Name, pgaccess.Analyzer.Name, jobpayload.Analyzer.Name,
	allfields.Analyzer.Name, conflictreason.Analyzer.Name,
}

// skipDirs are not walked. Neither is any directory whose name starts
// with "." or "_": the go tool's ./... skips those too, so golangci-lint
// never sees them (.git, and other checkouts under .claude/worktrees).
var skipDirs = map[string]bool{"node_modules": true, "dist": true, "cdk.out": true}

// directiveRE matches a nolint directive the way golangci-lint does: the
// comment text starts with "nolint", optionally followed by ":linters".
var directiveRE = regexp.MustCompile(`^//\s*nolint(:\S*)?(\s|$)`)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tools/lint/nolintguard <dir>")
		os.Exit(2)
	}
	problems, err := checkTree(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "nolintguard: %v\n", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "nolintguard: %d forbidden //nolint directive(s). Fix the code, or put a justified exception in .golangci.yml with a tools/lint/selftest case (docs/agents/lint.md 「その他の lint ルール」).\n", len(problems))
		os.Exit(1)
	}
}

func checkTree(root string) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		ps, err := checkFile(path, src)
		if err != nil {
			return err
		}
		problems = append(problems, ps...)
		return nil
	})
	return problems, err
}

// checkFile returns one problem per forbidden directive in src.
func checkFile(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, group := range f.Comments {
		for _, c := range group.List {
			m := directiveRE.FindStringSubmatch(c.Text)
			if m == nil {
				continue
			}
			pos := fset.Position(c.Pos())
			if why := forbidden(strings.TrimPrefix(m[1], ":")); why != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: %s: %s", pos.Filename, pos.Line, c.Text, why))
			}
		}
	}
	return problems, nil
}

// forbidden explains why a directive naming linters (comma-separated, ""
// for none) is not allowed, or returns "".
func forbidden(linters string) string {
	if linters == "" {
		return "a //nolint must name the linter it silences (//nolint:<linter> // <reason>)"
	}
	var hit []string
	for l := range strings.SplitSeq(linters, ",") {
		if l = strings.TrimSpace(l); l == "" || l == "all" {
			return "a //nolint must name the linter it silences, not all"
		}
		if slices.Contains(protected, l) {
			hit = append(hit, l)
		}
	}
	if len(hit) > 0 {
		return fmt.Sprintf("%s cannot be silenced with //nolint", strings.Join(hit, ", "))
	}
	return ""
}
