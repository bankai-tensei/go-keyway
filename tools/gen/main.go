// Command gen is the project's code generator and checker.
//
//	go run ./tools/gen <command> [flags]
//
// Run `go run ./tools/gen --help` for the command list. Templates are
// embedded with text/template + embed; generators validate everything
// first and write only if every check passes. Existing files are never
// overwritten (there is no --force).
//
// Exit status: 0 success, 1 failure (nothing written, or everything rolled
// back), 2 usage error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/apicheck"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/dynamogen"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/jobcron"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/markers"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/modrename"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/owners"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/repocheck"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/resource"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/samples"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

// command is one subcommand.
type command struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) error
}

func commands() []command {
	return []command{
		{"fmt", "rewrite api/openapi.yaml in canonical form (2-space yaml.v3 round trip)", runFmt},
		{"check", "verify the gen:insert markers, leftover scaffold TODOs, extension file names and the API conventions (incl. unreferenced schemas)", runCheck},
		{"resource", "add a CRUD resource: resource <name> [--store=pg|dynamo] --fields \"...\" [--singular <name>] [--dry-run]", runResource},
		{"job", "add an SQS job scaffold: job <name> --service=<resource> [--dry-run]", runJob},
		{"cron", "add a scheduled task scaffold: cron <name> --schedule \"rate(1 hour)\" --service=<resource> [--dry-run]", runCron},
		{"dynamo", "regenerate internal/gen/dynamo and infra/tables_gen.go from db/dynamo/*.yaml", runDynamo},
		{"remove-samples", "remove the template's samples (notes, bookmarks, index_note, cleanup): remove-samples [--dry-run]", runRemoveSamples},
		{"rename-module", "replace the module path (go.mod) everywhere: rename-module <new-module-path> [--dry-run]", runRenameModule},
	}
}

// errUsage means the usage text was already printed.
var errUsage = errors.New("usage")

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		os.Exit(2)
	default:
		_, _ = fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	cmds := commands()
	usage := func(w io.Writer) {
		_, _ = fmt.Fprintln(w, "usage: go run ./tools/gen <command> [flags]\n\ncommands:")
		for _, c := range cmds {
			_, _ = fmt.Fprintf(w, "  %-14s %s\n", c.name, c.summary)
		}
		_, _ = fmt.Fprintln(w, "\nRun from the repository root. `go run ./tools/gen <command> -h` shows command flags.")
	}
	if len(args) == 0 {
		usage(stderr)
		return errUsage
	}
	switch args[0] {
	case "-h", "-help", "--help", "help":
		usage(stdout)
		return nil
	}
	for _, c := range cmds {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
	usage(stderr)
	return errUsage
}

// specPath is the single OpenAPI file.
const specPath = "api/openapi.yaml"

func runFmt(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("fmt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	check := fs.Bool("check", false, "do not write; exit non-zero if the file is not canonical")
	if err := fs.Parse(args); err != nil {
		return err
	}
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{specPath}
	}
	var stale []string
	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out, err := yamlfmt.Format(src)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if string(out) == string(src) {
			continue
		}
		if *check {
			stale = append(stale, p)
			continue
		}
		if err := os.WriteFile(p, out, 0o644); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, "formatted", p)
	}
	if len(stale) > 0 {
		return fmt.Errorf("not canonical (run `go run ./tools/gen fmt`): %s", strings.Join(stale, ", "))
	}
	return nil
}

func runCheck(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	problems, err := markers.Check(*root)
	if err != nil {
		return err
	}
	// Beyond the markers: scaffold TODOs that outlived their stub (docs/agents/jobs-cron.md), the
	// undecided initial values of read-only fields (docs/agents/gen.md) and files named
	// after one resource that extend another (docs/agents/extending.md).
	for _, check := range []func(string) ([]string, error){jobcron.Leftovers, resource.Leftovers, owners.Misplaced, repocheck.Untested} {
		more, err := check(*root)
		if err != nil {
			return err
		}
		problems = append(problems, more...)
	}
	for _, p := range problems {
		_, _ = fmt.Fprintln(stderr, p)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d problem(s)", len(problems))
	}
	_, _ = fmt.Fprintf(stdout, "gen check: %d markers OK, no leftover scaffold TODOs, no misnamed extension files\n", len(markers.All))
	api, err := apicheck.Check(*root)
	if err != nil {
		return err
	}
	for _, p := range api {
		_, _ = fmt.Fprintln(stderr, p)
	}
	if len(api) > 0 {
		return fmt.Errorf("%d API convention problem(s)", len(api))
	}
	_, _ = fmt.Fprintln(stdout, "gen check: API conventions OK (operation owner, tag, operationId, handler placement, schema names, no unreferenced schemas)")
	return nil
}

func runDynamo(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("dynamo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("dynamo takes no arguments (it always reads every %s/*.yaml)", dynamogen.SpecDir)
	}
	res, err := dynamogen.Generate(*root)
	if err != nil {
		return err
	}
	for _, p := range res.Written {
		_, _ = fmt.Fprintln(stdout, "wrote", p)
	}
	for _, p := range res.Removed {
		_, _ = fmt.Fprintln(stdout, "removed", p)
	}
	if len(res.Written)+len(res.Removed) == 0 {
		_, _ = fmt.Fprintln(stdout, "gen dynamo: up to date")
	}
	return nil
}

const resourceUsage = `usage: go run ./tools/gen resource <name> --fields "<name:type,...>" [flags]

Adds a CRUD resource: OpenAPI paths and schemas, domain, service (+ test),
handler, repository (+ contract test), app-level HTTP test, wiring at the
gen:insert markers, and the migration + queries (pg) or the declaration
(dynamo); then runs make generate, go build and go vet. Nothing is written
if any check fails, and a failing build rolls every change back.

  <name>     PLURAL snake_case: notes, bookmarks, user_profiles
             (gen job / gen cron take the SINGULAR: --service=note)
  --fields  comma-separated name:type; types: string text int bool time uuid,
             a trailing ? makes a field nullable. name:type:readonly (also
             name:type?:readonly) makes a field server-managed: returned
             and stored, but not accepted from clients (not in <R>Input);
             Create sets it from initial<R>State (a TODO that make lint
             reports until you set the initial values), Update keeps it.
             name:uuid:ref=<resources> (also name:uuid?:ref=<resources>)
             references an EXISTING resource by its plural: the service
             takes that resource's repository and rejects (400, field
             error) an ID it cannot Get on Create and Update; pg adds an
             index migration, dynamo a by_<name> index; no foreign key.
             id, created_at and updated_at are implicit. Example:
             --fields "title:string,body:text,published_at:time?,status:string:readonly"
             --fields "room_id:uuid:ref=rooms,starts_at:time,ends_at:time"

The tests build valid inputs in one place, internal/service/servicetest/
<singular>.go (<R>Input): make them satisfy the business rules you add.

flags:
`

func runResource(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("resource", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), resourceUsage)
		fs.PrintDefaults()
	}
	store := fs.String("store", "", "pg or dynamo (default: default_store in gen.yaml)")
	fields := fs.String("fields", "", "the fields, e.g. \"title:string,body:text,published_at:time?,status:string:readonly,room_id:uuid:ref=rooms\"")
	singular := fs.String("singular", "", "singular snake_case name, required when it cannot be derived (e.g. news → news_item)")
	dryRun := fs.Bool("dry-run", false, "print the files to create and modify, write nothing")
	root := fs.String("root", ".", "repository root")
	pos, err := parseInterspersed(fs, args, "resource", "resource name", stderr)
	if err != nil {
		return err
	}
	return resource.Run(context.Background(), *root, resource.Spec{
		Name:     pos,
		Singular: *singular,
		Store:    resource.Store(*store),
		Fields:   *fields,
	}, resource.Options{DryRun: *dryRun, Stdout: stdout, Stderr: stderr})
}

// parseInterspersed parses args with fs, allowing flags before or after
// the one positional argument, which it returns.
func parseInterspersed(fs *flag.FlagSet, args []string, cmd, what string, stderr io.Writer) (string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return "", err
			}
			return "", errUsage
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos, args = append(pos, args[0]), args[1:]
	}
	if len(pos) != 1 {
		_, _ = fmt.Fprintf(stderr, "gen %s: want exactly one %s, got %d %q\n\n", cmd, what, len(pos), pos)
		fs.Usage()
		return "", errUsage
	}
	return pos[0], nil
}

const jobUsage = `usage: go run ./tools/gen job <name> --service=<resource> [flags]

Adds the scaffold of an SQS job: the payload type
internal/domain/job_<name>.go, a stub handler internal/handler/job/<name>.go
(it returns job.ErrNotImplemented), the test internal/app/job_<name>_test.go
(it expects that error, so implementing the handler forces rewriting it),
the registration line in internal/app/jobs.go and the queue line
k.addJob("<name>") in infra/stack.go; then runs go build, go vet (root and
infra/) and the scaffold test. Nothing is written if any check fails, and a
failing command rolls every change back. docs/agents/jobs-cron.md.

  <name>      snake_case, at most 32 characters: index_note, sync_user_ids
  --service   the SINGULAR snake_case name of the service the handler
              calls (handler.Deps.<X>Service), e.g. --service=note
              (gen resource takes the PLURAL: gen resource notes)

flags:
`

func runJob(args []string, stdout, stderr io.Writer) error {
	return runTask(jobcron.KindJob, jobUsage, args, stdout, stderr)
}

const cronUsage = `usage: go run ./tools/gen cron <name> --schedule "<expression>" --service=<resource> [flags]

Adds the scaffold of an EventBridge Scheduler cron: a stub handler
internal/handler/cron/<name>.go (it returns cron.ErrNotImplemented), the
test internal/app/cron_<name>_test.go (it expects that error, so
implementing the handler forces rewriting it), the registration line in
internal/app/cron.go and the schedule line k.addCron("<name>", "<expression>")
in infra/stack.go; then runs go build, go vet (root and infra/) and the
scaffold test. Nothing is written if any check fails, and a failing command
rolls every change back. docs/agents/jobs-cron.md.

  <name>      snake_case, at most 32 characters: cleanup, purge_drafts
  --schedule  EventBridge Scheduler expression, in UTC:
              rate(1 hour), rate(15 minutes), rate(2 days),
              cron(0 3 * * ? *) (6 fields: minutes hours day-of-month month
              day-of-week year; one of the day fields is ?).
              A cron is recurring: there is no one-off at(...) form
              (run a one-off task with a job, or invoke the cron
              function once by hand)
  --service   the SINGULAR snake_case name of the service the handler
              calls (handler.Deps.<X>Service), e.g. --service=note
              (gen resource takes the PLURAL: gen resource notes)

flags:
`

func runCron(args []string, stdout, stderr io.Writer) error {
	return runTask(jobcron.KindCron, cronUsage, args, stdout, stderr)
}

func runTask(kind jobcron.Kind, usage string, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet(string(kind), flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), usage)
		fs.PrintDefaults()
	}
	service := fs.String("service", "", "singular snake_case name of the service the handler calls, e.g. note")
	var schedule *string
	if kind == jobcron.KindCron {
		schedule = fs.String("schedule", "", "EventBridge Scheduler expression (UTC), e.g. \"rate(1 hour)\"")
	}
	dryRun := fs.Bool("dry-run", false, "print the files to create and modify, write nothing")
	root := fs.String("root", ".", "repository root")
	name, err := parseInterspersed(fs, args, string(kind), string(kind)+" name", stderr)
	if err != nil {
		return err
	}
	spec := jobcron.Spec{Kind: kind, Name: name, Service: *service}
	if schedule != nil {
		spec.Schedule = *schedule
	}
	return jobcron.Run(context.Background(), *root, spec, jobcron.Options{DryRun: *dryRun, Stdout: stdout, Stderr: stderr})
}

const removeSamplesUsage = `usage: go run ./tools/gen remove-samples [--dry-run]

Removes the template's samples (resource notes on pg, resource bookmarks on
DynamoDB, job index_note, cron cleanup): their files, their wiring at the
gen:insert markers and in infra/stack.go, their OpenAPI paths and schemas,
their migrations, NOTES_RETENTION, the tooling and tests that only make
sense with them (tools/gen/roundtrip, ...) and the <!-- sample --> blocks
of README.md and docs/agents/*.md; then runs make generate, go build, go vet and
gen check. tools/gen/internal/samples/manifest.go lists everything.

Nothing is written if a sample was modified, is half removed or its wiring
was edited (the differences are listed), and a failing command rolls every
change back. On a tree without samples it does nothing. docs/agents/template.md 「サンプルを消す」.

flags:
`

func runRemoveSamples(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("remove-samples", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), removeSamplesUsage)
		fs.PrintDefaults()
	}
	dryRun := fs.Bool("dry-run", false, "print the files to delete, modify and create, write nothing")
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "gen remove-samples takes no arguments, got %q\n\n", fs.Args())
		fs.Usage()
		return errUsage
	}
	return samples.Run(context.Background(), *root, samples.Options{DryRun: *dryRun, Stdout: stdout, Stderr: stderr})
}

const renameModuleUsage = `usage: go run ./tools/gen rename-module <new-module-path> [--dry-run]

Replaces the module path of go.mod with <new-module-path> everywhere: the
module lines of go.mod, infra/go.mod and tools/tools.mod, imports, the
generators' templates, .golangci.yml, string constants and documentation,
and the checksums of the samples (samples.sum, docs/examples) so that
gen remove-samples still works, in either order. Go files are gofmt'ed.
Then it runs make generate, go build and go vet (with the contract tag, and
infra/).

The template's GitHub URLs (README badges, SECURITY.md, the issue template)
are rewritten only when <new-module-path> is github.com/<owner>/<repo>;
otherwise they are left pointing at the template and listed for you to edit.

Nothing is written if the path is invalid (golang.org/x/mod/module.CheckPath:
a domain with a dot first, e.g. example.com/team/app), overlaps a
dependency, or the tree does not build; a failing command rolls every
change back. docs/agents/template.md 「モジュールパスを変える」.

flags:
`

func runRenameModule(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rename-module", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprint(fs.Output(), renameModuleUsage)
		fs.PrintDefaults()
	}
	dryRun := fs.Bool("dry-run", false, "print the files to modify and the commands to run, write nothing")
	root := fs.String("root", ".", "repository root")
	path, err := parseInterspersed(fs, args, "rename-module", "new module path", stderr)
	if err != nil {
		return err
	}
	return modrename.Run(context.Background(), *root, path, modrename.Options{DryRun: *dryRun, Stdout: stdout, Stderr: stderr})
}
