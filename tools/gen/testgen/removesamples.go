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

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/samples"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// checkRemoveSamples is `make test-remove-samples`: it proves that
// `gen remove-samples` turns the template into an application with no
// resource that passes every check, and that the generators then work
// from zero. In a scratch copy (own .env, compose project and ports, like
// the test-gen copies) it:
//
//  1. runs remove-samples --dry-run (nothing changes), then on a modified
//     sample (refused, nothing changes);
//  2. runs remove-samples, then again (nothing to do);
//  3. with no resource, job or cron at all: make generate changes nothing,
//     make lint, make lint-selftest, make test (with the infra/ stack tests), make
//     test-contract and make synth (which builds) pass;
//  4. generates a first pg resource (its migration must be 000001), a
//     dynamo resource, a job and a cron, and runs make ci there: generate
//     without diff, lint, lint-selftest, test, test-contract, test-gen
//     (pg and dynamo copies of the tree without samples), this check
//     (which skips: no samples), build and synth.
//
// In a tree without samples it skips: there is nothing to remove.
func checkRemoveSamples(ctx context.Context, root string, keep bool) (err error) {
	if !samples.Present(root) {
		fmt.Println("test-remove-samples: skipped: this tree has no samples (gen remove-samples already ran); the check only applies to the template")
		return nil
	}
	if st, err := os.Stat(filepath.Join(root, "infra", "node_modules")); err != nil || !st.IsDir() {
		return errors.New("infra/node_modules is missing; run make infra-deps (make test-remove-samples does), the check runs make synth and make ci")
	}
	start := time.Now()
	const prefix = "[remove-samples] "
	dir, err := os.MkdirTemp("", "gen-testremovesamples-")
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
	pgPort, err := scratch.FreePort(ctx)
	if err != nil {
		return err
	}
	dynPort, err := scratch.FreePort(ctx)
	if err != nil {
		return err
	}
	project := fmt.Sprintf("keyway-testremovesamples-%d", os.Getpid())
	dotenv := fmt.Sprintf("COMPOSE_PROJECT_NAME=%s\nPG_PORT=%d\nDYNAMO_PORT=%d\n", project, pgPort, dynPort)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o644); err != nil {
		return err
	}
	env := environment(project, pgPort, dynPort)
	run := func(ctx context.Context, w io.Writer, name string, args ...string) error {
		return scratch.Run(ctx, w, prefix, dir, env, name, args...)
	}
	sh := func(name string, args ...string) error { return run(ctx, os.Stdout, name, args...) }
	defer func() {
		down, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if derr := run(down, os.Stdout, "docker", "compose", "down", "-v", "--remove-orphans"); derr != nil {
			err = errors.Join(err, derr)
		}
	}()
	git := func(args ...string) error {
		return sh("git", append([]string{"-c", "user.name=test-gen", "-c", "user.email=test-gen@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	}
	clean := func(what string) error {
		return sh("bash", "-c", `out="$(git status --porcelain)"; if [ -n "$out" ]; then echo "`+what+`:"; echo "$out"; git diff; exit 1; fi`)
	}
	// gen captures the output of a gen command too.
	gen := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(ctx, io.MultiWriter(os.Stdout, &out), "go", append([]string{"run", "./tools/gen"}, args...)...)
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
	const modified = "internal/service/note.go"

	steps := []struct {
		name string
		fn   func() error
	}{
		{"git init", func() error { return git("init", "-q") }},
		{"link infra/node_modules", func() error { return linkNodeModules(root, dir, prefix) }},
		{"commit", func() error { return git("add", "-A") }},
		{"commit", func() error { return git("commit", "-q", "-m", "template") }},

		{"--dry-run writes nothing", func() error {
			out, err := gen("remove-samples", "--dry-run")
			if err != nil {
				return err
			}
			if err := expect(out, "delete  internal/service/note.go", "modify  internal/app/api.go", "dry run: nothing was written"); err != nil {
				return err
			}
			return clean("remove-samples --dry-run changed files")
		}},
		{"a modified sample is refused", func() error {
			f, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(modified)), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			if _, err := f.WriteString("\n// a local change\n"); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			out, err := gen("remove-samples")
			if err == nil {
				return errors.New("remove-samples succeeded on a modified sample")
			}
			if err := expect(out, "nothing was removed", "modified since the template", modified); err != nil {
				return err
			}
			if err := sh("bash", "-c", `test "$(git status --porcelain)" = " M `+modified+`"`); err != nil {
				return fmt.Errorf("the refused run changed the tree: %w", err)
			}
			return git("checkout", "--", modified)
		}},
		{"remove-samples", func() error {
			out, err := gen("remove-samples")
			if err != nil {
				return err
			}
			return expect(out, "gen remove-samples: done")
		}},
		{"remove-samples again does nothing", func() error {
			if err := git("add", "-A"); err != nil {
				return err
			}
			if err := git("commit", "-q", "-m", "remove the samples"); err != nil {
				return err
			}
			out, err := gen("remove-samples")
			if err != nil {
				return err
			}
			if err := expect(out, "already removed"); err != nil {
				return err
			}
			return clean("the second remove-samples changed files")
		}},
		{"no resource, job or cron is left", func() error {
			// Catches a sample added to the template but not to the
			// manifest (samples_test skips when the wiring is not all
			// listed, so this is where it fails).
			return sh("bash", "-c", `set -e
bad=0
left() { echo "left after remove-samples: $*"; bad=1; }
paths="$(grep -E '^  /' api/openapi.yaml | tr -d ' :')"; [ "$paths" = "/healthz" ] || left "OpenAPI paths: $paths"
grep -nE '^[[:space:]]*[[:alnum:]_]+Service[[:space:]]+\*service\.' internal/handler/server.go && left "handler.Deps services (above)"
grep -nE '^[[:space:]]*job\.Register\(' internal/app/jobs.go && left "job registrations (above)"
grep -nE '^[[:space:]]*r\.Register\(' internal/app/cron.go && left "cron registrations (above)"
grep -nE 'k\.add(Job|Cron)\("' infra/stack.go && left "queues or schedules in infra/stack.go (above)"
m="$(ls db/migrations | grep -v '^\.gitkeep$' || true)"; [ -z "$m" ] || left "migrations: $m"
d="$(ls db/dynamo 2>/dev/null | grep -E '\.ya?ml$' || true)"; [ -z "$d" ] || left "DynamoDB declarations: $d"
q="$(ls db/queries 2>/dev/null | grep -E '\.sql$' || true)"; [ -z "$q" ] || left "queries: $q"
exit $bad`)
		}},
		{"no resource: make generate changes nothing", func() error {
			if err := sh("make", "generate"); err != nil {
				return err
			}
			return clean("make generate changed files in the tree without samples")
		}},
		{"no resource: make lint", func() error { return sh("make", "lint") }},
		{"no resource: make lint-selftest", func() error { return sh("make", "lint-selftest") }},
		{"no resource: make test", func() error { return sh("make", "test") }},
		{"no resource: make test-contract", func() error { return sh("make", "test-contract") }},
		{"no resource: make synth", func() error { return sh("make", "synth") }},

		{"first pg resource", func() error {
			if _, err := gen("resource", "books", "--store=pg", "--fields", "title:string,isbn:string?,published_at:time?"); err != nil {
				return err
			}
			for _, f := range []string{"db/migrations/000001_create_books.up.sql", "db/migrations/000001_create_books.down.sql"} {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
					return fmt.Errorf("the first migration is not 000001: %w", err)
				}
			}
			return nil
		}},
		{"first dynamo resource", func() error {
			// A reference across stores (a dynamo resource to a pg one).
			_, err := gen("resource", "shelves", "--store=dynamo", "--fields", "label:string,capacity:int?,book_id:uuid?:ref=books")
			return err
		}},
		{"first job", func() error { _, err := gen("job", "notify_book", "--service=book"); return err }},
		{"first cron", func() error {
			_, err := gen("cron", "tidy_shelves", "--schedule", "rate(1 day)", "--service=shelf")
			return err
		}},
		{"commit", func() error { return git("add", "-A") }},
		{"commit", func() error { return git("commit", "-q", "-m", "first resources") }},
		{"make ci", func() error { return sh("make", "ci") }},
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
