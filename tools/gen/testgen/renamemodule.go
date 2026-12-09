package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/modrename"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/samples"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// templateModule is the template's module path. It is split in two so
// that gen rename-module, which rewrites the module path wherever it
// stands alone, leaves it alone: in a renamed tree (an application) this
// check skips.
const templateModule = "github.com/bankai-tensei" + "/go-keyway"

// renamedTo and renamedAgain are the paths the check renames the module to.
const (
	renamedTo    = "example.com/acme/myapp"
	renamedAgain = "example.com/acme/second"
)

// checkRenameModule is `make test-rename-module`: it proves that
// `gen rename-module` turns the template into a module of another path
// that passes the checks, without hand edits. In a scratch copy (own .env)
// it:
//
//  1. refuses an invalid path and runs --dry-run (nothing changes either
//     time);
//  2. renames to example.com/acme/myapp, then checks that the old path is
//     left only in the template's GitHub URLs (listed in the output) and
//     in no file path, that the three go.mod files have the new path, and
//     that renaming again to the same path does nothing;
//  3. commits, and runs make generate (no change), make lint (golangci-lint
//     with the renamed depguard rules and goimports prefix, keywaylint,
//     gen check), make lint-selftest (the depguard rules still fire under
//     the new path) and make test (the samples' checksums and copies,
//     analyzers, generators; the infra/ stack tests when
//     infra/node_modules exists);
//  4. runs gen remove-samples on the renamed tree (the samples must still
//     be recognised as untouched), commits, and renames once more, now
//     without samples (gen rename-module itself runs make generate, go
//     build and go vet), then runs make lint and make test there.
//
// make test-contract is not run: no database code depends on the module
// path, and go vet -tags contract (inside gen rename-module) and
// keywaylint (make lint, with the contract tag) compile the contract
// tests. It skips outside the template itself (a renamed tree, or one
// whose samples were removed).
func checkRenameModule(ctx context.Context, root string, keep bool) error {
	goMod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	if m := modfile.ModulePath(goMod); m != templateModule {
		fmt.Printf("test-rename-module: skipped: the module is %s, not the template's (gen rename-module already ran); the check only applies to the template\n", m)
		return nil
	}
	if !samples.Present(root) {
		fmt.Println("test-rename-module: skipped: this tree has no samples (gen remove-samples already ran); the check only applies to the template")
		return nil
	}
	start := time.Now()
	const prefix = "[rename-module] "
	dir, err := os.MkdirTemp("", "gen-testrenamemodule-")
	if err != nil {
		return err
	}
	if keep {
		fmt.Printf("%sscratch copy: %s\n", prefix, dir)
	} else {
		defer os.RemoveAll(dir)
	}
	if err := scratch.Copy(root, dir); err != nil {
		return err
	}
	// No compose service is started (no test-contract), but the copy gets
	// its own .env anyway, so nothing in it can reach another checkout's
	// databases.
	pgPort, err := scratch.FreePort(ctx)
	if err != nil {
		return err
	}
	dynPort, err := scratch.FreePort(ctx)
	if err != nil {
		return err
	}
	project := fmt.Sprintf("keyway-testrenamemodule-%d", os.Getpid())
	dotenv := fmt.Sprintf("COMPOSE_PROJECT_NAME=%s\nPG_PORT=%d\nDYNAMO_PORT=%d\n", project, pgPort, dynPort)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o644); err != nil {
		return err
	}
	env := environment(project, pgPort, dynPort)
	run := func(w io.Writer, name string, args ...string) error {
		return scratch.Run(ctx, w, prefix, dir, env, name, args...)
	}
	sh := func(name string, args ...string) error { return run(os.Stdout, name, args...) }
	git := func(args ...string) error {
		return sh("git", append([]string{"-c", "user.name=test-gen", "-c", "user.email=test-gen@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	}
	commit := func(msg string) error {
		if err := git("add", "-A"); err != nil {
			return err
		}
		return git("commit", "-q", "-m", msg)
	}
	clean := func(what string) error {
		return sh("bash", "-c", `out="$(git status --porcelain)"; if [ -n "$out" ]; then echo "`+what+`:"; echo "$out"; git diff | head -200; exit 1; fi`)
	}
	gen := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(io.MultiWriter(os.Stdout, &out), "go", append([]string{"run", "./tools/gen"}, args...)...)
		return out.String(), err
	}
	expect := func(out string, parts ...string) error {
		for _, p := range parts {
			if !strings.Contains(out, p) {
				return fmt.Errorf("output does not contain %q", p)
			}
		}
		return nil
	}

	steps := []struct {
		name string
		fn   func() error
	}{
		{"git init", func() error { return git("init", "-q") }},
		{"link infra/node_modules", func() error { return linkNodeModules(root, dir, prefix) }},
		{"commit", func() error { return commit("template") }},

		{"an invalid path is refused", func() error {
			out, err := gen("rename-module", "myapp")
			if err == nil {
				return errors.New("rename-module accepted myapp")
			}
			if err := expect(out, "nothing was renamed", "missing dot in first path element"); err != nil {
				return err
			}
			return clean("the refused rename-module changed files")
		}},
		{"--dry-run writes nothing", func() error {
			out, err := gen("rename-module", renamedTo, "--dry-run")
			if err != nil {
				return err
			}
			if err := expect(out, "modify  go.mod", "modify  tools/tools.mod", "modify  "+samples.SumFile, "dry run: nothing was written"); err != nil {
				return err
			}
			return clean("rename-module --dry-run changed files")
		}},
		{"rename-module " + renamedTo, func() error {
			out, err := gen("rename-module", renamedTo)
			if err != nil {
				return err
			}
			return expect(out, "gen rename-module: done", "Left alone", "README.md:", "SECURITY.md:", ".github/ISSUE_TEMPLATE/config.yml:")
		}},
		{"the old module path is left only in URLs", func() error { return leftovers(dir, templateModule, renamedTo) }},
		{"rename-module to the same path does nothing", func() error {
			if err := commit("rename the module"); err != nil {
				return err
			}
			out, err := gen("rename-module", renamedTo)
			if err != nil {
				return err
			}
			if err := expect(out, "nothing to do"); err != nil {
				return err
			}
			return clean("the second rename-module changed files")
		}},
		{"make generate changes nothing", func() error {
			if err := sh("make", "generate"); err != nil {
				return err
			}
			return clean("make generate changed files in the renamed tree")
		}},
		{"make lint", func() error { return sh("make", "lint") }},
		{"make lint-selftest", func() error { return sh("make", "lint-selftest") }},
		{"make test", func() error { return sh("make", "test") }},

		// The other order (rename after remove-samples) is the next step.
		{"remove-samples after rename-module", func() error {
			out, err := gen("remove-samples")
			if err != nil {
				return err
			}
			if err := expect(out, "gen remove-samples: done"); err != nil {
				return err
			}
			return commit("remove the samples")
		}},
		{"rename-module without samples", func() error {
			out, err := gen("rename-module", renamedAgain)
			if err != nil {
				return err
			}
			if err := expect(out, "gen rename-module: done"); err != nil {
				return err
			}
			if err := leftovers(dir, renamedTo, renamedAgain); err != nil {
				return err
			}
			return commit("rename the module again")
		}},
		{"without samples: make lint", func() error { return sh("make", "lint") }},
		{"without samples: make test", func() error { return sh("make", "test") }},
	}
	for _, s := range steps {
		fmt.Printf("%s--- %s\n", prefix, s.name)
		if err := s.fn(); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	fmt.Printf("%sOK in %s\n", prefix, time.Since(start).Round(time.Second))
	return nil
}

// leftovers checks the tree under dir after renaming oldPath to newPath:
// oldPath stands alone only right after "://" (the template's GitHub
// URLs, which gen rename-module leaves), in no file path, and the three
// go.mod files declare newPath.
func leftovers(dir, oldPath, newPath string) error {
	files, err := scratch.Files(dir)
	if err != nil {
		return err
	}
	var bad []string
	for _, f := range files {
		if _, n, _ := modrename.Replace(f, oldPath, newPath, false); n > 0 {
			bad = append(bad, f+": the file path still has "+oldPath)
		}
		st, err := os.Lstat(filepath.Join(dir, f))
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return err
		}
		if bytes.IndexByte(b, 0) >= 0 {
			continue // binary, as gen rename-module skips it
		}
		if _, n, _ := modrename.Replace(string(b), oldPath, newPath, false); n > 0 {
			bad = append(bad, fmt.Sprintf("%s: %d occurrence(s) of %s left (outside URLs)", f, n, oldPath))
		}
	}
	for _, m := range []struct{ file, want string }{{"go.mod", newPath}, {"infra/go.mod", newPath + "/infra"}, {"tools/tools.mod", newPath + "/tools"}} {
		b, err := os.ReadFile(filepath.Join(dir, m.file))
		if err != nil {
			return err
		}
		if got := modfile.ModulePath(b); got != m.want {
			bad = append(bad, fmt.Sprintf("%s: module %s, want %s", m.file, got, m.want))
		}
	}
	if len(bad) > 0 {
		return errors.New(strings.Join(bad, "\n"))
	}
	return nil
}
