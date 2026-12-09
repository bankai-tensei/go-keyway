// Package jobcron implements `gen job` and `gen cron`: the scaffold of an
// SQS job or an EventBridge Scheduler cron, generated from the same
// templates the hand-written samples' scaffold commits follow line for
// line (index_note: `gen job index_note --service=note`; cleanup: `gen
// cron cleanup --schedule "rate(1 hour)" --service=note`).
//
// A job is a payload type (internal/domain/job_<name>.go), a stub handler
// (internal/handler/job/<name>.go), a test that expects the stub's error
// (internal/app/job_<name>_test.go), its registration line (gen:insert:
// app-jobs) and its queue line (gen:insert:infra-jobs). A cron is a stub
// handler (internal/handler/cron/<name>.go), a test (internal/app/
// cron_<name>_test.go), its registration line (gen:insert:app-crons) and
// its schedule line (gen:insert:infra-crons).
//
// New validates the request against the tree; Build computes the complete
// plan without writing anything; plan.Apply writes it.
package jobcron

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/owners"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").ParseFS(templateFS, "templates/*.tmpl"))

// Kind is job or cron.
type Kind string

// Kinds.
const (
	KindJob  Kind = "job"
	KindCron Kind = "cron"
)

// Files the generator edits or reads.
const (
	JobsPath   = "internal/app/jobs.go"
	CronPath   = "internal/app/cron.go"
	InfraPath  = "infra/stack.go"
	ServerPath = "internal/handler/server.go"
	ServiceDir = "internal/service"
	DomainDir  = "internal/domain"
)

// Spec is the user's request.
type Spec struct {
	Kind     Kind
	Name     string // snake_case job or cron name
	Service  string // --service: singular snake_case resource name (note)
	Schedule string // --schedule (cron only)
}

// Task is a validated Spec with every derived name.
type Task struct {
	Kind      Kind
	Name      string // index_note
	Go        string // IndexNote
	Service   string // note
	ServiceGo string // Note (the service is service.NoteService)
	IDField   string // NoteID, the example payload field
	IDTag     string // note_id
	Schedule  string // cron only
}

// Service is one service of handler.Deps.
type Service struct {
	Go    string // Note (field NoteService *service.NoteService)
	Snake string // note, from internal/service/<snake>.go; "" if not found
}

// Flag is how --service names the service.
func (s Service) Flag() string {
	if s.Snake != "" {
		return s.Snake
	}
	return s.Go
}

// Services returns the services in handler.Deps (fields `XService
// *service.XService` of internal/handler/server.go), in declaration order.
func Services(root string) ([]Service, error) {
	path := filepath.Join(root, filepath.FromSlash(ServerPath))
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("reading the services from handler.Deps: %w", err)
	}
	var out []Service
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Deps" {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return false
		}
		found = true
		for _, fld := range st.Fields.List {
			star, ok := fld.Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			sel, ok := star.X.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "service" {
				continue
			}
			for _, n := range fld.Names {
				if g, ok := strings.CutSuffix(n.Name, "Service"); ok && g != "" && sel.Sel.Name == n.Name {
					out = append(out, Service{Go: g})
				}
			}
		}
		return false
	})
	if !found {
		return nil, fmt.Errorf("%s: no struct type Deps (the services job and cron handlers call)", ServerPath)
	}
	// The snake_case name is the file that declares the service.
	files, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(ServiceDir), "*.go"))
	for i, s := range out {
		for _, file := range files {
			base := strings.TrimSuffix(filepath.Base(file), ".go")
			if strings.HasSuffix(base, "_test") || names.Go(base) != s.Go {
				continue
			}
			src, err := os.ReadFile(file)
			if err == nil && regexp.MustCompile(`(?m)^type\s+`+s.Go+`Service\s+struct\b`).Match(src) {
				out[i].Snake = base
			}
		}
	}
	return out, nil
}

// New validates spec against the tree under root and derives every name.
// All problems are reported together.
func New(root string, spec Spec) (*Task, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	t := &Task{Kind: spec.Kind, Name: spec.Name, Go: names.Go(spec.Name), Service: spec.Service, Schedule: spec.Schedule}
	what := string(spec.Kind)

	switch {
	case spec.Name == "":
		fail("missing %s name: gen %s <name> (snake_case, e.g. index_note)", what, what)
	case !names.IsSnake(spec.Name) || !domain.ValidJobName(spec.Name):
		fail("%s name %q: must be snake_case matching %s and at most %d characters (domain.ValidJobName: the name is part of the queue/schedule name)", what, spec.Name, names.SnakePattern, domain.MaxJobNameLen)
	}

	services, err := Services(root)
	if err != nil {
		return nil, err
	}
	var flags []string
	for _, s := range services {
		flags = append(flags, s.Flag())
	}
	existing := strings.Join(flags, ", ")
	if existing == "" {
		existing = "none (generate a resource first: go run ./tools/gen resource ...)"
	}
	i := slices.IndexFunc(services, func(s Service) bool { return s.Snake == spec.Service || (s.Snake == "" && s.Go == spec.Service) })
	switch {
	case spec.Service == "":
		fail("--service is required: the singular snake_case name of the service the handler calls (handler.Deps.<X>Service); existing services: %s", existing)
	case i < 0:
		hint := ""
		if one, ok := names.Singular(spec.Service); ok && slices.ContainsFunc(services, func(s Service) bool { return s.Snake == one }) {
			hint = fmt.Sprintf(" (--service takes the singular: --service=%s)", one)
		}
		fail("--service=%s: handler.Deps (%s) has no such service%s; existing services: %s", spec.Service, ServerPath, hint, existing)
	default:
		t.ServiceGo = services[i].Go
		t.Service = services[i].Flag()
		t.IDField = t.ServiceGo + "ID"
		t.IDTag = t.Service + "_id"
	}

	switch spec.Kind {
	case KindCron:
		if err := ValidateSchedule(spec.Schedule); err != nil {
			errs = append(errs, err)
		}
	case KindJob:
		if spec.Schedule != "" {
			fail("--schedule is for crons only (a job runs when a service enqueues it)")
		}
	default:
		fail("unknown kind %q", spec.Kind)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return t, nil
}

// target is one file of the task: its path and template.
type target struct{ Path, Template string }

func (t *Task) targets() []target {
	if t.Kind == KindJob {
		return []target{
			{DomainDir + "/job_" + t.Name + ".go", "job_domain.go.tmpl"},
			{"internal/handler/job/" + t.Name + ".go", "job_handler.go.tmpl"},
			{"internal/app/job_" + t.Name + "_test.go", "job_app_test.go.tmpl"},
		}
	}
	return []target{
		{"internal/handler/cron/" + t.Name + ".go", "cron_handler.go.tmpl"},
		{"internal/app/cron_" + t.Name + "_test.go", "cron_app_test.go.tmpl"},
	}
}

// Files returns the slash paths of the files a job or cron named name
// consists of (for tools that strip one: tools/gen/roundtrip).
func Files(kind Kind, name string) []string {
	var out []string
	for _, tg := range (&Task{Kind: kind, Name: name}).targets() {
		out = append(out, tg.Path)
	}
	return out
}

// insertion is one line added at a gen:insert marker.
type insertion struct{ file, marker, line string }

func (t *Task) wiring() []insertion {
	svc := "s." + t.ServiceGo + "Service"
	if t.Kind == KindJob {
		return []insertion{
			{JobsPath, "app-jobs", "job.Register(r, job." + t.Go + "(" + svc + "))"},
			{InfraPath, "infra-jobs", "k.addJob(" + strconv.Quote(t.Name) + ")"},
		}
	}
	return []insertion{
		{CronPath, "app-crons", "r.Register(" + strconv.Quote(t.Name) + ", cron." + t.Go + "(" + svc + "))"},
		{InfraPath, "infra-crons", "k.addCron(" + strconv.Quote(t.Name) + ", " + strconv.Quote(t.Schedule) + ")"},
	}
}

// registered are the patterns that mean the name is already in use, per
// file: a registration or infra line spelled any way (another schedule,
// another service), or a payload type answering to the name.
func (t *Task) registered() map[string]*regexp.Regexp {
	q := regexp.QuoteMeta(strconv.Quote(t.Name))
	if t.Kind == KindJob {
		return map[string]*regexp.Regexp{
			JobsPath:  regexp.MustCompile(`\bjob\.` + t.Go + `\(`),
			InfraPath: regexp.MustCompile(`\bk\.addJob\(\s*` + q + `\s*\)`),
		}
	}
	return map[string]*regexp.Regexp{
		CronPath:  regexp.MustCompile(`\.Register\(\s*` + q + `\s*,`),
		InfraPath: regexp.MustCompile(`\bk\.addCron\(\s*` + q + `\s*,`),
	}
}

// Title is the plan title, the command line that reproduces the task.
func (t *Task) Title() string {
	if t.Kind == KindJob {
		return fmt.Sprintf("job %s --service=%s", t.Name, t.Service)
	}
	return fmt.Sprintf("cron %s --schedule %q --service=%s", t.Name, t.Schedule, t.Service)
}

// testName is the scaffold test's name.
func (t *Task) testName() string {
	if t.Kind == KindJob {
		return "TestJob_" + t.Go
	}
	return "TestCron_" + t.Go
}

// Build computes the full plan for t under root and checks that it can be
// applied: every target is absent, the name is not registered or declared
// anywhere yet, no Go declaration clashes, every marker is present exactly
// once. Nothing is written.
func Build(root string, t *Task) (*plan.Plan, error) {
	match := "TestJobsMatchInfra"
	if t.Kind == KindCron {
		match = "TestCronsMatchInfra"
	}
	p := &plan.Plan{
		Title: t.Title(),
		Then: [][]string{
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./internal/..."},
			{"go", "-C", "infra", "vet", "./..."},
			{"go", "test", "./internal/app", "-run", "^(" + match + "|" + t.testName() + ")$"},
		},
		// On the unmodified tree too: a failure afterwards is then the
		// generator's only if these passed before (plan.Apply).
		PreCheck: [][]string{
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./internal/..."},
			{"go", "-C", "infra", "vet", "./..."},
		},
	}
	var errs []error
	for _, tg := range t.targets() {
		var buf bytes.Buffer
		if err := templates.ExecuteTemplate(&buf, tg.Template, t); err != nil {
			return nil, fmt.Errorf("template %s: %w", tg.Template, err)
		}
		b, err := gofile.Format(tg.Path, buf.Bytes())
		if err != nil {
			return nil, fmt.Errorf("generator bug: %w", err)
		}
		p.Creates = append(p.Creates, plan.Create{Path: tg.Path, Content: b})
	}
	if err := p.CheckAbsent(root); err != nil {
		errs = append(errs, err)
	}
	if err := plan.CheckDecls(root, p.Creates, "choose another "+string(t.Kind)+" name"); err != nil {
		errs = append(errs, err)
	}
	if rs, err := owners.Existing(root); err != nil {
		errs = append(errs, err)
	} else if r, match, ok := owners.Owner(string(t.Kind)+"_"+t.Name, rs); ok {
		errs = append(errs, fmt.Errorf("the %s's files (internal/app/%s_%s_test.go) would belong to resource %s by the naming rule (a file whose name starts with %q is that resource's extension, docs/agents/extending.md 「名前の衝突」); choose another %s name", t.Kind, t.Kind, t.Name, r.Plural, match+"_", t.Kind))
	}
	if t.Kind == KindJob {
		if f, err := payloadNamed(root, t.Name); err != nil {
			errs = append(errs, err)
		} else if f != "" {
			errs = append(errs, fmt.Errorf("%s already declares a payload whose JobName is %q; choose another job name", f, t.Name))
		}
	}
	mods, err := t.wire(root)
	if err != nil {
		errs = append(errs, err)
	}
	p.Modifies = mods
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("gen %s %s: nothing was written:\n%w", t.Kind, t.Name, err)
	}
	return p, nil
}

// payloadNamed returns the internal/domain file whose JobName returns name.
func payloadNamed(root, name string) (string, error) {
	re := regexp.MustCompile(`JobName\(\)\s+string\s*\{\s*return\s+` + regexp.QuoteMeta(strconv.Quote(name)) + `\s*\}`)
	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(DomainDir), "*.go"))
	if err != nil {
		return "", err
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		if re.MatchString(strings.Join(codeLines(src), "\n")) {
			return DomainDir + "/" + filepath.Base(f), nil
		}
	}
	return "", nil
}

// codeLines returns the lines of src that are not line comments.
func codeLines(src []byte) []string {
	var out []string
	for l := range strings.SplitSeq(string(src), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "//") {
			out = append(out, l)
		}
	}
	return out
}

// wire inserts the lines at the markers, after checking that the name is
// not registered in any spelling, and reformats the edited files.
func (t *Task) wire(root string) ([]plan.Modify, error) {
	var errs []error
	reg := t.registered()
	var mods []plan.Modify
	for _, in := range t.wiring() {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(in.file)))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if re := reg[in.file]; re != nil {
			if l := slices.IndexFunc(codeLines(src), re.MatchString); l >= 0 {
				errs = append(errs, fmt.Errorf("%s: the %s %q is already there (%s); choose another name", in.file, t.Kind, t.Name, strings.TrimSpace(codeLines(src)[l])))
				continue
			}
		}
		out, err := gofile.Insert(in.file, src, in.marker, in.line)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if out, err = gofile.Gofmt(in.file, out); err != nil {
			errs = append(errs, err)
			continue
		}
		mods = append(mods, plan.Modify{Path: in.file, Content: out, Changes: []string{fmt.Sprintf("at gen:insert:%-12s %s", in.marker, in.line)}})
	}
	return mods, errors.Join(errs...)
}

// Options control Run.
type Options struct {
	// DryRun prints the plan and writes nothing.
	DryRun bool
	// SkipThen writes the files but does not run the follow-up commands
	// (tests and tools that drive the generator programmatically).
	SkipThen bool
	Stdout   io.Writer
	Stderr   io.Writer
}

// Run validates spec, builds the plan and applies it (or prints it).
func Run(ctx context.Context, root string, spec Spec, opt Options) error {
	t, err := New(root, spec)
	if err != nil {
		return fmt.Errorf("gen %s: nothing was written:\n%w", spec.Kind, err)
	}
	p, err := Build(root, t)
	if err != nil {
		return err
	}
	if opt.DryRun {
		p.Print(opt.Stdout)
		_, _ = fmt.Fprintln(opt.Stdout, "dry run: nothing was written")
		return nil
	}
	if err := p.Apply(ctx, root, plan.Options{RunThen: !opt.SkipThen, Stdout: opt.Stdout, Stderr: opt.Stderr}); err != nil {
		return err
	}
	for _, c := range p.Creates {
		_, _ = fmt.Fprintln(opt.Stdout, "created ", c.Path)
	}
	for _, m := range p.Modifies {
		_, _ = fmt.Fprintln(opt.Stdout, "modified", m.Path)
	}
	if opt.SkipThen {
		_, _ = fmt.Fprintln(opt.Stdout, "not run: go build, go vet, the scaffold test (run them before using it)")
		return nil
	}
	_, _ = fmt.Fprint(opt.Stdout, t.nextSteps())
	return nil
}

// nextSteps is what the agent does after generating.
func (t *Task) nextSteps() string {
	if t.Kind == KindJob {
		return fmt.Sprintf(`gen job %[1]s: done; the repository builds and the scaffold test passes.
The handler is a stub that fails every message (job.ErrNotImplemented). Next:
  1. internal/domain/job_%[1]s.go: add the IDs the job needs to %[2]sJob
     (uuid.UUID fields with snake_case json tags, e.g. %[3]s uuid.UUID `+"`json:\"%[4]s\"`"+`).
  2. Write the %[5]sService method the job calls, idempotent (reload the current
     state by ID), in internal/service/%[6]s_<topic>.go with its test
     (example: docs/examples/internal/service/note_index.go.txt).
  3. internal/handler/job/%[1]s.go: replace the stub's return with that call.
  4. Enqueue it from the service after TxRunner.Run returns:
     s.jobs.Enqueue(ctx, domain.%[2]sJob{...}) (txenqueue checks the placement).
  5. internal/app/job_%[1]s_test.go expects job.ErrNotImplemented, so it fails
     once the handler is implemented: rewrite it to test what the job does.
Then run: make lint && make test
`, t.Name, t.Go, t.IDField, t.IDTag, t.ServiceGo, t.Service)
	}
	return fmt.Sprintf(`gen cron %[1]s: done (%[2]s, UTC); the repository builds and the scaffold test passes.
The handler is a stub that fails every run (cron.ErrNotImplemented). Next:
  1. Write the %[3]sService method the cron calls, taking ev.ScheduledTime
     (not the current time) and idempotent, in internal/service/%[4]s_<topic>.go
     with its test. Large deletes/updates: batches inside the 3,000-row
     transaction limit and a time budget (docs/agents/jobs-cron.md 「大量削除・更新の型」;
     example: docs/examples/internal/service/note_cleanup.go.txt).
  2. internal/handler/cron/%[1]s.go: replace the stub's return with that call.
  3. internal/app/cron_%[1]s_test.go expects cron.ErrNotImplemented, so it fails
     once the handler is implemented: rewrite it to test what the cron does.
Then run: make lint && make test   (run it now: go run ./cmd/cron %[1]s)
`, t.Name, t.Schedule, t.ServiceGo, t.Service)
}
