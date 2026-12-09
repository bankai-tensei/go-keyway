package jobcron

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// These tests generate into scratch copies of the repository. Only
// TestRollbackAfterInfraModified and TestKeptWhenBrokenBefore run the
// follow-up commands; `make
// test-gen` builds, lints and tests generated jobs and crons. Their names
// must not be ones tools/gen/testgen generates (it runs these tests in its
// copies).

func copyRepo(t *testing.T) string {
	t.Helper()
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := scratch.Copy(root, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		m[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func assertUnchanged(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, b := range before {
		if a, ok := after[p]; !ok {
			t.Errorf("%s was deleted", p)
		} else if a != b {
			t.Errorf("%s was modified", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s was created", p)
		}
	}
}

func run(t *testing.T, root string, spec Spec, opt Options) (string, error) {
	t.Helper()
	var out bytes.Buffer
	opt.Stdout, opt.Stderr = &out, &out
	err := Run(t.Context(), root, spec, opt)
	return out.String(), err
}

func wantErr(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one mentioning %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error does not mention %q:\n%v", p, err)
		}
	}
}

// TestScaffoldTestFailsReadably: the generated test builds the registry
// with an empty handler.Deps. Once the handler is implemented it calls a
// nil service; the scaffold test must then fail with a message that says
// what to do, not crash the test binary with a nil-pointer panic.
func TestScaffoldTestFailsReadably(t *testing.T) {
	root := copyRepo(t)
	for _, s := range []Spec{
		{Kind: KindJob, Name: "readable_job", Service: "note"},
		{Kind: KindCron, Name: "readable_cron", Service: "note", Schedule: "rate(1 day)"},
	} {
		if out, err := run(t, root, s, Options{SkipThen: true}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	implement := func(rel, src string) {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	implement("internal/handler/job/readable_job.go", `package job

import (
	"context"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

func ReadableJob(svc *service.NoteService) func(context.Context, domain.ReadableJobJob) error {
	return func(ctx context.Context, p domain.ReadableJobJob) error { return svc.Index(ctx, uuid.Nil) }
}
`)
	implement("internal/handler/cron/readable_cron.go", `package cron

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/service"
)

func ReadableCron(svc *service.NoteService) Handler {
	return func(ctx context.Context, ev Event) error { return svc.DeleteExpired(ctx, ev.ScheduledTime) }
}
`)
	for _, name := range []string{"TestJob_ReadableJob", "TestCron_ReadableCron"} {
		cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-run", "^"+name+"$", "./internal/app/")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("%s passed against an implemented handler:\n%s", name, out)
		}
		if bytes.Contains(out, []byte("[signal SIGSEGV")) || bytes.Contains(out, []byte("panic: runtime error")) {
			t.Errorf("%s crashed instead of failing readably:\n%s", name, out)
		}
		if !bytes.Contains(out, []byte("no longer the stub")) {
			t.Errorf("%s: output does not say the handler is no longer the stub:\n%s", name, out)
		}
	}
}

func TestRejectedWritesNothing(t *testing.T) {
	root := copyRepo(t)
	before := tree(t, root)
	cases := []struct {
		name string
		spec Spec
		want []string
	}{
		{"existing job", Spec{Kind: KindJob, Name: "index_note", Service: "note"},
			[]string{"internal/handler/job/index_note.go already exists", "internal/domain/job_index_note.go already declares a payload", "internal/app/jobs.go: the job \"index_note\" is already there", "infra/stack.go: the job \"index_note\" is already there"}},
		{"existing cron, other schedule and service", Spec{Kind: KindCron, Name: "cleanup", Service: "bookmark", Schedule: "rate(2 hours)"},
			[]string{"internal/handler/cron/cleanup.go already exists", "internal/app/cron.go: the cron \"cleanup\" is already there", "infra/stack.go: the cron \"cleanup\" is already there"}},
		{"clash with the job package", Spec{Kind: KindJob, Name: "register", Service: "note"},
			[]string{"would declare Register, which internal/handler/job/job.go already declares"}},
		{"clash with the cron package", Spec{Kind: KindCron, Name: "handler", Service: "note", Schedule: "rate(1 day)"},
			[]string{"would declare Handler, which internal/handler/cron/cron.go already declares"}},
		{"unknown service", Spec{Kind: KindJob, Name: "x_job", Service: "gadget"},
			[]string{"--service=gadget", "existing services: note, bookmark"}},
		{"plural service", Spec{Kind: KindJob, Name: "x_job", Service: "notes"},
			[]string{"--service takes the singular: --service=note"}},
		{"missing service", Spec{Kind: KindCron, Name: "x_cron", Schedule: "rate(1 hour)"},
			[]string{"--service is required", "existing services: note, bookmark"}},
		{"invalid name", Spec{Kind: KindJob, Name: "IndexNote", Service: "note"},
			[]string{"job name \"IndexNote\": must be snake_case"}},
		{"name with a digit inside a word", Spec{Kind: KindJob, Name: "a1b", Service: "note"},
			[]string{"must be snake_case"}},
		{"name too long", Spec{Kind: KindCron, Name: "rebuild_search_index_for_all_ids2", Service: "note", Schedule: "rate(1 hour)"},
			[]string{"at most 32 characters"}},
		{"missing name", Spec{Kind: KindJob, Service: "note"}, []string{"missing job name"}},
		{"schedule on a job", Spec{Kind: KindJob, Name: "x_job", Service: "note", Schedule: "rate(1 hour)"},
			[]string{"--schedule is for crons only"}},
		{"invalid schedule", Spec{Kind: KindCron, Name: "x_cron", Service: "note", Schedule: "rate(1 hours)"},
			[]string{"rate(1 hour)"}},
		{"every problem at once", Spec{Kind: KindCron, Name: "Bad", Service: "nope", Schedule: "hourly"},
			[]string{"must be snake_case", "--service=nope", "must be rate(...) or cron(...)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := run(t, root, c.spec, Options{SkipThen: true})
			wantErr(t, err, append(c.want, "nothing was written")...)
		})
	}
	assertUnchanged(t, before, tree(t, root))
}

// TestNameOwnedByResource: gen job posting_digest writes
// internal/domain/job_posting_digest.go and
// internal/app/job_posting_digest_test.go, which by the naming rule
// (docs/agents/extending.md 「名前の衝突」) belong to a resource job_postings.
func TestNameOwnedByResource(t *testing.T) {
	root := copyRepo(t)
	harness := filepath.Join(root, "internal/repository/contracttest/job_posting.go")
	if err := os.WriteFile(harness, []byte("package contracttest\n\nfunc JobPostingHarness() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err := run(t, root, Spec{Kind: KindJob, Name: "posting_digest", Service: "note"}, Options{SkipThen: true})
	wantErr(t, err, `the job's files (internal/app/job_posting_digest_test.go) would belong to resource job_postings`, "nothing was written")
	assertUnchanged(t, before, tree(t, root))
}

func TestMissingMarker(t *testing.T) {
	root := copyRepo(t)
	path := filepath.Join(root, "infra", "stack.go")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(b, []byte("// gen:insert:infra-crons"), nil, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err = run(t, root, Spec{Kind: KindCron, Name: "x_cron", Service: "note", Schedule: "rate(1 hour)"}, Options{SkipThen: true})
	wantErr(t, err, `marker "// gen:insert:infra-crons" not found`, "nothing was written")
	assertUnchanged(t, before, tree(t, root))
}

func TestDryRunWritesNothing(t *testing.T) {
	root := copyRepo(t)
	before := tree(t, root)
	out, err := run(t, root, Spec{Kind: KindCron, Name: "purge_drafts", Service: "bookmark", Schedule: "cron(0 3 * * ? *)"}, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`gen cron purge_drafts --schedule "cron(0 3 * * ? *)" --service=bookmark`,
		"create  internal/handler/cron/purge_drafts.go",
		"create  internal/app/cron_purge_drafts_test.go",
		`r.Register("purge_drafts", cron.PurgeDrafts(s.BookmarkService))`,
		`k.addCron("purge_drafts", "cron(0 3 * * ? *)")`,
		"run     go -C infra vet ./...",
		"dry run: nothing was written",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	assertUnchanged(t, before, tree(t, root))
}

// TestSecondAfterFirst generates two jobs and two crons: each line goes
// above its marker, after the earlier ones, and the files are as planned.
func TestSecondAfterFirst(t *testing.T) {
	root := copyRepo(t)
	specs := []Spec{
		{Kind: KindJob, Name: "first_job", Service: "note"},
		{Kind: KindJob, Name: "second_job", Service: "bookmark"},
		{Kind: KindCron, Name: "first_cron", Service: "bookmark", Schedule: "rate(5 minutes)"},
		{Kind: KindCron, Name: "second_cron", Service: "note", Schedule: "cron(0 3 ? * MON *)"},
	}
	for _, s := range specs {
		if out, err := run(t, root, s, Options{SkipThen: true}); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	inOrder := func(file string, lines ...string) {
		t.Helper()
		src := read(file)
		at := 0
		for _, l := range lines {
			i := strings.Index(src[at:], l)
			if i < 0 {
				t.Fatalf("%s: %q missing or out of order:\n%s", file, l, src)
			}
			at += i + len(l)
		}
	}
	inOrder(JobsPath, "job.Register(r, job.IndexNote(s.NoteService))", "job.Register(r, job.FirstJob(s.NoteService))",
		"job.Register(r, job.SecondJob(s.BookmarkService))", "// gen:insert:app-jobs")
	inOrder(CronPath, `r.Register("cleanup", cron.Cleanup(s.NoteService))`, `r.Register("first_cron", cron.FirstCron(s.BookmarkService))`,
		`r.Register("second_cron", cron.SecondCron(s.NoteService))`, "// gen:insert:app-crons")
	inOrder(InfraPath, `k.addJob("index_note")`, `k.addJob("first_job")`, `k.addJob("second_job")`, "// gen:insert:infra-jobs",
		`k.addCron("cleanup", "rate(1 hour)")`, `k.addCron("first_cron", "rate(5 minutes)")`,
		`k.addCron("second_cron", "cron(0 3 ? * MON *)")`, "// gen:insert:infra-crons")
	for _, want := range []struct{ file, text string }{
		{"internal/domain/job_second_job.go", "func (SecondJobJob) JobName() string { return \"second_job\" }"},
		{"internal/domain/job_second_job.go", "e.g. BookmarkID uuid.UUID `json:\"bookmark_id\"`"},
		{"internal/handler/job/second_job.go", "func SecondJob(svc *service.BookmarkService) func(context.Context, domain.SecondJobJob) error {"},
		{"internal/app/job_second_job_test.go", "func TestJob_SecondJob(t *testing.T) {"},
		{"internal/handler/cron/first_cron.go", "func FirstCron(svc *service.BookmarkService) Handler {"},
		{"internal/app/cron_first_cron_test.go", `err := r.Dispatch(t.Context(), "first_cron", servicetest.Start)`},
	} {
		if !strings.Contains(read(want.file), want.text) {
			t.Errorf("%s lacks %q", want.file, want.text)
		}
	}

	// Owned finds them by the service their handler takes (make test-gen
	// runs this in copies with more jobs); Strip removes them again.
	mine := []Spec{{Kind: KindJob, Name: "second_job"}, {Kind: KindCron, Name: "first_cron"}}
	owned, err := Owned(root, "Bookmark")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range mine {
		if !slices.Contains(owned, s) {
			t.Errorf("Owned(Bookmark) = %v, want it to contain %v", owned, s)
		}
		if err := Strip(root, s.Kind, s.Name); err != nil {
			t.Fatal(err)
		}
	}
	if owned, _ := Owned(root, "Bookmark"); slices.ContainsFunc(mine, func(s Spec) bool { return slices.Contains(owned, s) }) {
		t.Errorf("after Strip, Owned(Bookmark) = %v", owned)
	}
	if strings.Contains(read(InfraPath), "second_job") || strings.Contains(read(CronPath), "first_cron") {
		t.Error("Strip left a line behind")
	}
}

// TestRollbackAfterInfraModified: a follow-up command that fails after
// internal/app/jobs.go and infra/stack.go (the other module) were written
// restores both and removes the created files.
func TestRollbackAfterInfraModified(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go build in a copy of the repository")
	}
	root := copyRepo(t)
	// Breaks the scaffold test run only, and only once the job exists: the
	// tree builds and vets before and after writing (the pre-check passes),
	// so the failure is the written files' and everything is rolled back.
	probe := "package app\n\nimport \"os\"\n\nfunc init() {\n\tif _, err := os.Stat(\"../domain/job_rollback_probe.go\"); err == nil {\n\t\tpanic(\"zz_broken_test.go: the probe job exists\")\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "zz_broken_test.go"), []byte(probe), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	out, err := run(t, root, Spec{Kind: KindJob, Name: "rollback_probe", Service: "note"}, Options{})
	wantErr(t, err, "`go test ./internal/app -run ^(TestJobsMatchInfra|TestJob_RollbackProbe)$` failed after writing the files", "every change was rolled back")
	if !strings.Contains(out, "zz_broken_test.go: the probe job exists") {
		t.Errorf("the failing command's output is not shown:\n%s", out)
	}
	assertUnchanged(t, before, tree(t, root))
}

// TestKeptWhenBrokenBefore: a tree that does not build before generation
// (the infra module here), and still does not afterwards for the same
// reason, keeps the generated files and says the tree was broken before.
func TestKeptWhenBrokenBefore(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go build in a copy of the repository")
	}
	root := copyRepo(t)
	if err := os.WriteFile(filepath.Join(root, "infra", "zz_broken.go"), []byte("package main\n\nvar _ int = \"not an int\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, root, Spec{Kind: KindJob, Name: "kept_probe", Service: "note"}, Options{})
	wantErr(t, err, "already broken before generation", "zz_broken.go", "generated files are KEPT")
	if !errors.Is(err, plan.ErrKeptBroken) {
		t.Errorf("error does not wrap plan.ErrKeptBroken: %v", err)
	}
	for _, f := range []string{"internal/domain/job_kept_probe.go", "internal/handler/job/kept_probe.go"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s was not kept: %v", f, err)
		}
	}
}

func TestServices(t *testing.T) {
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Services(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Service{{Go: "Note", Snake: "note"}, {Go: "Bookmark", Snake: "bookmark"}}; !slices.Equal(got[:2], want) {
		t.Errorf("Services = %v, want %v first", got, want)
	}
	owned, err := Owned(root, "Note")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []Spec{{Kind: KindJob, Name: "index_note"}, {Kind: KindCron, Name: "cleanup"}} {
		if !slices.Contains(owned, want) {
			t.Errorf("Owned(Note) = %v, want it to contain %v", owned, want)
		}
	}
	if slices.ContainsFunc(owned, func(s Spec) bool { return s.Name == "first_job" }) {
		t.Errorf("Owned(Note) = %v: a job of another service", owned)
	}
}
