package modrename

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
)

func TestReplace(t *testing.T) {
	const o, n = "github.com/o/r", "example.com/x/y"
	tests := []struct {
		name, in, want string
		urls           bool
		count          int
		urlLines       []int
	}{
		{"module line", "module github.com/o/r\n", "module example.com/x/y\n", false, 1, nil},
		{"import", "\t\"github.com/o/r/internal/domain\"\n", "\t\"example.com/x/y/internal/domain\"\n", false, 1, nil},
		{"sub-module", "module github.com/o/r/infra", "module example.com/x/y/infra", false, 1, nil},
		{"version suffix", "require github.com/o/r v1.0.0", "require example.com/x/y v1.0.0", false, 1, nil},
		{"directory", "testdata/src/github.com/o/r/internal/x.go", "testdata/src/example.com/x/y/internal/x.go", false, 1, nil},
		{"pkg.go.dev link", "https://pkg.go.dev/github.com/o/r/internal", "https://pkg.go.dev/example.com/x/y/internal", false, 1, nil},
		{"longer last element", "github.com/o/r2 github.com/o/r-x github.com/o/r.v2", "github.com/o/r2 github.com/o/r-x github.com/o/r.v2", false, 0, nil},
		{"longer first element", "xgithub.com/o/r", "xgithub.com/o/r", false, 0, nil},
		{"URL left", "a\n[b](https://github.com/o/r/actions) github.com/o/r", "a\n[b](https://github.com/o/r/actions) example.com/x/y", false, 1, []int{2}},
		{"URL rewritten", "a\nhttps://github.com/o/r/security", "a\nhttps://example.com/x/y/security", true, 1, []int{2}},
		{"none", "nothing here", "nothing here", false, 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, count, lines := Replace(tt.in, o, n, tt.urls)
			if got != tt.want || count != tt.count || !slices.Equal(lines, tt.urlLines) {
				t.Errorf("Replace(%q) = %q, %d, %v; want %q, %d, %v", tt.in, got, count, lines, tt.want, tt.count, tt.urlLines)
			}
		})
	}
}

// tree writes files into a fresh git repository (scratch.Files asks git).
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for f, s := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(context.Background(), "git", "init", "-q")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return root
}

const goMod = "module github.com/o/r\n\ngo 1.27\n\nrequire github.com/google/uuid v1.6.0\n"

func TestBuild(t *testing.T) {
	root := tree(t, map[string]string{
		"go.mod":       goMod,
		"infra/go.mod": "module github.com/o/r/infra\n\ngo 1.27\n",
		"internal/app/app.go": "package app\n\nimport \"github.com/o/r/internal/domain\"\n\n" +
			"var m = map[string]string{\n\t\"github.com/o/r/internal/domain\": \"a\",\n\t\"short\":                          \"b\",\n}\n\nvar _ = domain.X\n",
		"README.md": "[![ci](https://github.com/o/r/actions/workflows/ci.yml/badge.svg)](https://github.com/o/r/actions)\n" +
			"Module `github.com/o/r`; not github.com/o/r2.\n",
		"lint/testdata/src/github.com/o/r/internal/x.go": "package x // github.com/o/r\n",
		"lint/testdata/src/github.com/o/r/internal/y.go": "package y\n",
	})
	res, err := Build(root, "example.org/team/app")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range res.Plan.Modifies {
		got[m.Path] = string(m.Content)
	}
	for _, c := range res.Plan.Creates {
		got[c.Path] = string(c.Content)
	}
	want := map[string]string{
		"go.mod":       strings.Replace(goMod, "github.com/o/r", "example.org/team/app", 1),
		"infra/go.mod": "module example.org/team/app/infra\n\ngo 1.27\n",
		// gofmt realigns the map literal.
		"internal/app/app.go": "package app\n\nimport \"example.org/team/app/internal/domain\"\n\n" +
			"var m = map[string]string{\n\t\"example.org/team/app/internal/domain\": \"a\",\n\t\"short\":" +
			strings.Repeat(" ", len(`"example.org/team/app/internal/domain"`)-len(`"short"`)+1) + "\"b\",\n}\n\nvar _ = domain.X\n",
		"README.md": "[![ci](https://github.com/o/r/actions/workflows/ci.yml/badge.svg)](https://github.com/o/r/actions)\n" +
			"Module `example.org/team/app`; not github.com/o/r2.\n",
		"lint/testdata/src/example.org/team/app/internal/x.go": "package x // example.org/team/app\n",
		"lint/testdata/src/example.org/team/app/internal/y.go": "package y\n",
	}
	for f, w := range want {
		if got[f] != w {
			t.Errorf("%s:\n got %q\nwant %q", f, got[f], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("the plan writes %d files, want %d: %v", len(got), len(want), got)
	}
	if d := []string{"lint/testdata/src/github.com/o/r/internal/x.go", "lint/testdata/src/github.com/o/r/internal/y.go"}; !slices.Equal(res.Plan.Deletes, d) {
		t.Errorf("Deletes = %v, want %v", res.Plan.Deletes, d)
	}
	if !slices.Equal(res.URLs, []string{"README.md:1"}) || res.URLsRewritten {
		t.Errorf("URLs = %v (rewritten %v), want README.md:1 left alone", res.URLs, res.URLsRewritten)
	}

	// Write it (without the follow-up commands): the old directory is gone.
	if err := res.Plan.Apply(context.Background(), root, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "lint/testdata/src/github.com")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory named after the old module path is still there (%v)", err)
	}
}

func TestBuildGitHubURLs(t *testing.T) {
	root := tree(t, map[string]string{
		"go.mod":      goMod,
		"SECURITY.md": "Report at https://github.com/o/r/security/advisories/new\n",
	})
	res, err := Build(root, "github.com/me/app")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.Plan.Modifies {
		if m.Path == "SECURITY.md" && string(m.Content) != "Report at https://github.com/me/app/security/advisories/new\n" {
			t.Errorf("SECURITY.md = %q", m.Content)
		}
	}
	if !res.URLsRewritten || !slices.Equal(res.URLs, []string{"SECURITY.md:1"}) {
		t.Errorf("URLs = %v (rewritten %v), want SECURITY.md:1 rewritten", res.URLs, res.URLsRewritten)
	}
	// Not github.com/<owner>/<repo>: the URL has no obvious new address.
	res, err = Build(root, "github.com/me/app/v2")
	if err != nil {
		t.Fatal(err)
	}
	if res.URLsRewritten {
		t.Error("URLs rewritten for github.com/me/app/v2")
	}
}

func TestBuildRefuses(t *testing.T) {
	root := tree(t, map[string]string{"go.mod": goMod, "a.go": "package a\n"})
	tests := []struct{ path, want string }{
		{"myapp", "missing dot in first path element"},
		{"Example.com/app", "invalid char"},
		{"example.com/a b", "invalid char"},
		{"github.com/goo", "the dependency github.com/google/uuid starts with it"},
		{"github.com/google/uuid/app", "it is under the dependency github.com/google/uuid"},
	}
	for _, tt := range tests {
		_, err := Build(root, tt.path)
		if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "nothing was renamed") {
			t.Errorf("Build(%q) = %v, want an error containing %q", tt.path, err, tt.want)
		}
	}
	if _, err := Build(root, "github.com/o/r"); !errors.Is(err, ErrSame) {
		t.Errorf("Build(the same path) = %v, want ErrSame", err)
	}
}

func TestBuildRefusesMoveOntoAFile(t *testing.T) {
	root := tree(t, map[string]string{
		"go.mod":                         goMod,
		"td/github.com/o/r/x.go":         "package x\n",
		"td/example.org/team/other/x.go": "package other\n",
	})
	_, err := Build(root, "example.org/team/other")
	if err == nil || !strings.Contains(err.Error(), "td/example.org/team/other/x.go already exists") {
		t.Fatalf("Build = %v, want a refusal to move onto an existing file", err)
	}
}
