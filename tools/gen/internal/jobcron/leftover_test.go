package jobcron

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const (
	stubJob = `package job

func A() error {
	// TODO(gen job): replace with a call to svc
	return ErrNotImplemented
}
`
	implementedJob = `package job

// B calls the service. ErrNotImplemented in a comment does not count.
func B() error {
	// TODO(gen job): replace with a call to svc, e.g. return svc.B(ctx, p.NoteID)
	return nil
}
`
	payloadTODO = `package domain

type XJob struct {
	// TODO(gen job): add the IDs the job needs
}
`
	testTODO = `package app

// TODO(gen job): the handler is still the stub
func TestJob_X(t *testing.T) {}
`
)

func TestLeftovers(t *testing.T) {
	root := writeTree(t, map[string]string{
		// a: still the stub: its TODOs are allowed.
		"internal/handler/job/a.go":  stubJob,
		"internal/domain/job_a.go":   payloadTODO,
		"internal/app/job_a_test.go": testTODO,
		// b: implemented: every TODO of b is a leftover.
		"internal/handler/job/b.go":  implementedJob,
		"internal/domain/job_b.go":   payloadTODO,
		"internal/app/job_b_test.go": testTODO,
		// c: a cron whose handler was deleted.
		"internal/app/cron_c_test.go": "package app\n\n// TODO(gen cron): the handler is still the stub\n",
		// A TODO copied into a file of no scaffold.
		"internal/service/note_x.go": "package service\n\n// TODO(gen job): replace\n",
		"internal/handler/cron/d.go": "package cron\n\nfunc D() error { return nil }\n",
	})
	got, err := Leftovers(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"internal/app/cron_c_test.go:3: TODO(gen cron) left over: the cron \"c\" has no handler internal/handler/cron/c.go any more",
		"internal/app/job_b_test.go:3: TODO(gen job) left over: the handler internal/handler/job/b.go no longer returns job.ErrNotImplemented",
		"internal/domain/job_b.go:4: TODO(gen job) left over: the handler internal/handler/job/b.go no longer returns job.ErrNotImplemented",
		"internal/handler/job/b.go:5: TODO(gen job) left over: the handler internal/handler/job/b.go no longer returns job.ErrNotImplemented",
		"internal/service/note_x.go:3: TODO(gen job) left over: internal/service/note_x.go is not a file of a gen job scaffold",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d:\n got  %s\n want %s...", i, got[i], want[i])
		}
	}
}

// A freshly generated scaffold has TODOs and passes: make test-gen runs
// make lint (incl. gen check) on fresh scaffolds of every kind, and the
// real templates are checked here too.
func TestLeftoversFreshScaffold(t *testing.T) {
	files := map[string]string{}
	for _, kind := range []Kind{KindJob, KindCron} {
		task := &Task{Kind: kind, Name: "sync_ids", Go: "SyncIds", Service: "note", ServiceGo: "Note", IDField: "NoteID", IDTag: "note_id", Schedule: "rate(1 hour)"}
		for _, tg := range task.targets() {
			var buf strings.Builder
			if err := templates.ExecuteTemplate(&buf, tg.Template, task); err != nil {
				t.Fatal(err)
			}
			b := buf.String()
			if !strings.Contains(b, "TODO(gen "+string(kind)+")") {
				t.Fatalf("%s has no TODO(gen %s): the test proves nothing", tg.Path, kind)
			}
			files[tg.Path] = b
		}
	}
	got, err := Leftovers(writeTree(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 0 {
		t.Fatalf("fresh scaffolds reported:\n%s", strings.Join(got, "\n"))
	}
}
