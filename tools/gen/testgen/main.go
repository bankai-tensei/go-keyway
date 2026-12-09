// Command testgen is `make test-gen`: it proves that the generators'
// output builds, lints and passes the same tests on both stores.
//
// For each store (pg, dynamo), in parallel, it copies the working tree to
// a scratch directory and there:
//
//  1. generates `widgets` (every field type, nullable and not, with names
//     that are easy to misspell: url, user_id, api_key, ip, owner_id, and
//     two read-only fields: status, reviewed_at) and
//     three more resources whose first required field is of another type
//     (so every type's HTTP validation case runs once), plus one resource
//     with only nullable fields, plus one with reference fields (a required
//     one to widgets and a nullable one to another resource:
//     name:uuid:ref=<resources>) — through the real CLI, which itself runs
//     make generate, go build and go vet;
//  2. generates jobs and crons with awkward names (sync_user_ids, a
//     32-character name, every schedule form) for the freshly generated
//     widgets and for the store's sample resource (notes or bookmarks;
//     skipped in a tree whose samples were removed) — through the real
//     CLI, which runs go build, go vet (root and infra/) and the scaffold
//     test;
//  3. checks that gen check (make lint) reports the undecided initial
//     values of widgets' read-only fields, decides them (readonly.go),
//     commits, runs make generate again and checks that nothing changed;
//  4. runs make lint (incl. keywaylint and `cd infra && go vet ./...`),
//     make test (incl. TestJobsMatchInfra / TestCronsMatchInfra, the
//     scaffold tests, and the infra/ stack tests when infra/node_modules
//     exists in the working tree: it is linked into the copy, so
//     TestDeclaredJobsAndCrons checks every generated queue and schedule)
//     and make test-contract;
//  5. runs the mistake scenarios of scenarios.go: a field added to the
//     schema, the OpenAPI spec and the queries only, and an operation
//     removed from the spec, must each fail a machine check that names
//     what to fix.
//
// Isolation: each copy has its own .env with a unique COMPOSE_PROJECT_NAME
// and free ports, and every configuration variable inherited from the
// caller (e.g. the developer's .env exported by make) is removed from the
// environment (the list is read from internal/platform/config, so a new
// variable is scrubbed without editing this file). It never touches the
// developer's compose project or working tree and can run while `make dev`
// is running. The compose project is brought down (`docker compose down
// -v`) and the copy deleted when the run ends, also on failure or
// interrupt.
//
// With -remove-samples it runs the check of `gen remove-samples` instead
// (make test-remove-samples, removesamples.go), with -rename-module the
// check of `gen rename-module` (make test-rename-module, renamemodule.go).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/samples"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// resources are generated in order into each copy.
var resources = map[string][][]string{
	"pg": {
		{"widgets", "--fields", widgetFields},
		{"counters", "--fields", "count:int,label:string?,enabled:bool?"},
		{"bookings", "--fields", "widget_id:uuid:ref=widgets,starts_at:time,counter_id:uuid?:ref=counters"},
		{"events", "--fields", "starts_at:time,note:text?,score:int?"},
		{"tokens", "--fields", "value:uuid,expires_at:time?,owner_id:uuid?"},
	},
	"dynamo": {
		{"widgets", "--fields", widgetFields},
		{"toggles", "--fields", "on_state:bool,label:text?"},
		{"memos", "--fields", "body:text,pinned_at:time?"},
		{"pins", "--fields", "widget_id:uuid:ref=widgets,label:string,memo_id:uuid?:ref=memos"},
		{"drafts", "--fields", "title:string?,due_at:time?,size:int?"},
	},
}

// tasks are the jobs and crons generated into each copy, after resources.
var tasks = map[string][][]string{
	"pg": {
		{"job", "sync_user_ids", "--service=widget"},
		{"cron", "rebuild_search_index_for_all_ids", "--schedule", "cron(0 3 * * ? *)", "--service=widget"},
		{"job", "touch_note", "--service=note"},
		{"cron", "purge_notes", "--schedule", "rate(15 minutes)", "--service=note"},
	},
	"dynamo": {
		{"job", "rebuild_search_index_for_all_ids", "--service=widget"},
		{"cron", "sync_user_ids", "--schedule", "rate(1 day)", "--service=widget"},
		{"job", "archive_bookmark", "--service=bookmark"},
		{"cron", "expire_bookmarks", "--schedule", "cron(0 9 ? * MON-FRI *)", "--service=bookmark"},
	},
}

// widgetFields uses every type, nullable and not, awkward names, and two
// read-only (server-managed) fields, one in the middle and one nullable at
// the end (decideReadOnly in readonly.go sets their initial values).
const widgetFields = "url:string,user_id:uuid,api_key:string?,name:text,count:int,enabled:bool,status:string:readonly,due_at:time," +
	"ip:text?,score:int?,active:bool?,seen_at:time?,owner_id:uuid?,reviewed_at:time?:readonly"

// lintMu serializes make lint between the parallel copies.
var lintMu sync.Mutex

// scrubbed are removed from the environment of every command, besides
// the project's configuration variables (configVariables): compose's and
// make's own (the caller is often `make test-gen`).
var scrubbed = []string{
	"COMPOSE_PROJECT_NAME", "COMPOSE_FILE", "COMPOSE_PROFILES",
	"MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES",
}

// configVariables returns every environment variable name that
// internal/platform/config mentions: the string literals of its non-test
// files that look like one (FOO_BAR).
func configVariables(root string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(root, "internal", "platform", "config", "*.go"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, err := strconv.Unquote(lit.Value); err == nil && envName.MatchString(v) && !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
			return true
		})
	}
	if !slices.Contains(out, "DATABASE_URL") || !slices.Contains(out, "TABLE_PREFIX") {
		return nil, fmt.Errorf("internal/platform/config: found only %v; the scrub list would miss variables (did the config package change shape?)", out)
	}
	return out, nil
}

var envName = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)+$`)

func main() {
	keep := flag.Bool("keep", false, "keep the scratch copies (compose is still brought down)")
	only := flag.String("store", "pg,dynamo", "comma-separated stores to check")
	removeSamples := flag.Bool("remove-samples", false, "instead, check gen remove-samples in a scratch copy (make test-remove-samples)")
	renameModule := flag.Bool("rename-module", false, "instead, check gen rename-module in a scratch copy (make test-rename-module)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root, err := scratch.Root()
	if err != nil {
		fmt.Fprintln(os.Stderr, "test-gen:", err)
		os.Exit(1)
	}

	vars, err := configVariables(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "test-gen:", err)
		os.Exit(1)
	}
	scrubbed = append(scrubbed, vars...)
	if *removeSamples {
		if err := checkRemoveSamples(ctx, root, *keep); err != nil {
			fmt.Fprintln(os.Stderr, "test-remove-samples: FAIL:", err)
			os.Exit(1)
		}
		return
	}
	if *renameModule {
		if err := checkRenameModule(ctx, root, *keep); err != nil {
			fmt.Fprintln(os.Stderr, "test-rename-module: FAIL:", err)
			os.Exit(1)
		}
		return
	}

	stores := strings.Split(*only, ",")
	errs := make([]error, len(stores))
	var wg sync.WaitGroup
	for i, store := range stores {
		if _, ok := resources[store]; !ok {
			fmt.Fprintf(os.Stderr, "test-gen: unknown store %q\n", store)
			os.Exit(2)
		}
		wg.Go(func() { errs[i] = run(ctx, root, store, *keep) })
	}
	wg.Wait()
	failed := false
	for i, store := range stores {
		if errs[i] != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "test-gen [%s]: FAIL: %v\n", store, errs[i])
		} else {
			fmt.Printf("test-gen [%s]: OK\n", store)
		}
	}
	if failed {
		os.Exit(1)
	}
}

func run(ctx context.Context, root, store string, keep bool) (err error) {
	start := time.Now()
	prefix := fmt.Sprintf("[%s] ", store)
	dir, err := os.MkdirTemp("", "gen-testgen-"+store+"-")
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
	project := fmt.Sprintf("keyway-testgen-%s-%d", store, os.Getpid())
	dotenv := fmt.Sprintf("COMPOSE_PROJECT_NAME=%s\nPG_PORT=%d\nDYNAMO_PORT=%d\n", project, pgPort, dynPort)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o644); err != nil {
		return err
	}
	env := environment(project, pgPort, dynPort)
	sh := func(ctx context.Context, name string, args ...string) error {
		return scratch.Run(ctx, os.Stdout, prefix, dir, env, name, args...)
	}
	// Bring compose down even if the run failed or was interrupted (with a
	// fresh context: ctx may be cancelled).
	defer func() {
		down, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if derr := sh(down, "docker", "compose", "down", "-v", "--remove-orphans"); derr != nil {
			err = errors.Join(err, derr)
		}
	}()

	git := func(args ...string) error {
		return sh(ctx, "git", append([]string{"-c", "user.name=test-gen", "-c", "user.email=test-gen@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	}
	steps := []func() error{
		func() error { return git("init", "-q") },
		func() error { return linkNodeModules(root, dir, prefix) },
		func() error { return git("add", "-A") },
		func() error { return git("commit", "-q", "-m", "base") },
	}
	for _, args := range resources[store] {
		a := append([]string{"run", "./tools/gen", "resource"}, args...)
		a = append(a, "--store="+store)
		steps = append(steps, func() error { return sh(ctx, "go", a...) })
	}
	for _, args := range tasks[store] {
		if svc := strings.TrimPrefix(args[len(args)-1], "--service="); slices.Contains(samples.Services, svc) && !samples.Present(root) {
			fmt.Printf("%sskipped: gen %s %s (--service=%s is a sample, and this tree's samples were removed)\n", prefix, args[0], args[1], svc)
			continue
		}
		a := append([]string{"run", "./tools/gen"}, args...)
		steps = append(steps, func() error { return sh(ctx, "go", a...) })
	}
	steps = append(steps,
		func() error { return decideReadOnly(ctx, dir, env, prefix, store) }, // readonly.go
		func() error { return git("add", "-A") },
		func() error { return git("commit", "-q", "-m", "generated") },
		func() error { return sh(ctx, "make", "generate") },
		func() error {
			return sh(ctx, "bash", "-c", `out="$(git status --porcelain)"; if [ -n "$out" ]; then echo "make generate changed generated files:"; echo "$out"; git diff; exit 1; fi`)
		},
		func() error { return sh(ctx, "go", "build", "./...") },
		func() error {
			// golangci-lint refuses to run twice at once (it holds a lock).
			lintMu.Lock()
			defer lintMu.Unlock()
			return sh(ctx, "make", "lint")
		},
		func() error { return sh(ctx, "make", "test") },
		func() error { return sh(ctx, "make", "test-contract") },
		func() error { return runScenarios(ctx, dir, env, prefix, store) }, // scenarios.go
	)
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	fmt.Printf("%sdone in %s\n", prefix, time.Since(start).Round(time.Second))
	return nil
}

// linkNodeModules links the working tree's infra/node_modules into the
// copy: the infra/ stack tests need Node (jsii), and make test runs them
// when infra/node_modules exists. It is git-ignored, so it is not copied;
// the link is excluded in the copy's .git/info/exclude (a symlink does not
// match the directory pattern in .gitignore), so neither git add nor a
// nested scratch copy (the generator's own tests) picks it up.
func linkNodeModules(root, dir, prefix string) error {
	if st, err := os.Stat(filepath.Join(root, "infra", "node_modules")); errors.Is(err, os.ErrNotExist) || (err == nil && !st.IsDir()) {
		fmt.Printf("%sinfra stack tests: skipped (no infra/node_modules; run make infra-deps); make lint still vets infra/ and make test runs TestJobsMatchInfra / TestCronsMatchInfra\n", prefix)
		return nil
	} else if err != nil {
		return err
	}
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(exclude, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString("\n/infra/node_modules\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Symlink(filepath.Join(root, "infra", "node_modules"), filepath.Join(dir, "infra", "node_modules"))
}

// environment is the caller's environment without the scrubbed variables,
// plus this copy's compose settings.
func environment(project string, pgPort, dynPort int) []string {
	var env []string
	// The forbidigo exception for this os.Environ is in .golangci.yml.
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(scrubbed, k) {
			env = append(env, kv)
		}
	}
	return append(env,
		"COMPOSE_PROJECT_NAME="+project,
		fmt.Sprintf("PG_PORT=%d", pgPort),
		fmt.Sprintf("DYNAMO_PORT=%d", dynPort),
	)
}
