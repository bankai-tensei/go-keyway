package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckFile(t *testing.T) {
	cases := []struct {
		comment string
		want    string // "" = allowed
	}{
		{"//nolint:errorlint // sentinel identity is the point", ""},
		{"//nolint:errcheck,gosec // reason", ""},
		// golangci-lint reads any comment starting with "nolint" as a
		// directive, prose included.
		{"// nolint is mentioned in prose here", "must name the linter"},
		{"// see the nolintguard docs", ""},
		{"//nolint", "must name the linter"},
		{"//nolint // because", "must name the linter"},
		{"// nolint", "must name the linter"},
		{"//nolint:all // everything", "not all"},
		{"//nolint:depguard // layer", "depguard cannot be silenced"},
		{"//nolint:forbidigo // env", "forbidigo cannot be silenced"},
		{"//nolint:errcheck,forbidigo // mixed", "forbidigo cannot be silenced"},
		{"//nolint:nolintlint // meta", "nolintlint cannot be silenced"},
		{"//nolint:txenqueue // custom", "txenqueue cannot be silenced"},
		{"//nolint:txctx // custom", "txctx cannot be silenced"},
		{"//nolint:pgaccess // custom", "pgaccess cannot be silenced"},
		{"//nolint:jobpayload // custom", "jobpayload cannot be silenced"},
		{"//nolint:allfields // custom", "allfields cannot be silenced"},
		{"//nolint:conflictreason // custom", "conflictreason cannot be silenced"},
		{"//nolint:keywaylint // custom", "keywaylint cannot be silenced"},
	}
	for _, c := range cases {
		src := "package p\n\nfunc f() {\n\t_ = 1 " + c.comment + "\n}\n"
		got, err := checkFile("p.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case c.want == "" && len(got) > 0:
			t.Errorf("%q: rejected: %v", c.comment, got)
		case c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)):
			t.Errorf("%q: got %v, want one problem mentioning %q", c.comment, got, c.want)
		}
	}
}

// A directive-looking string literal is not a directive.
func TestCheckFileIgnoresStrings(t *testing.T) {
	src := "package p\n\nvar s = `//nolint:depguard // x`\n"
	got, err := checkFile("p.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Errorf("string literal reported: %v", got)
	}
}

// The walk covers nested packages and skips node_modules and the
// directories ./... skips (other checkouts live under .claude/worktrees).
func TestCheckTree(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("infra/stack.go", "package main\n\nvar _ = 1 //nolint:forbidigo // x\n")
	write("infra/node_modules/x/y.go", "package y\n\nvar _ = 1 //nolint\n")
	write(".claude/worktrees/x/y.go", "package y\n\nvar _ = 1 //nolint\n")
	write("_scratch/y.go", "package y\n\nvar _ = 1 //nolint\n")
	write("ok.go", "package p\n")
	got, err := checkTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0], filepath.Join("infra", "stack.go")) {
		t.Errorf("got %v, want one problem in infra/stack.go", got)
	}
}

// The repository itself passes (make lint runs the command too; this makes
// a regression visible in make test).
func TestRepositoryIsClean(t *testing.T) {
	got, err := checkTree(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		t.Error(p)
	}
}
