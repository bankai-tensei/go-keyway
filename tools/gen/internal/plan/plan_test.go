package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, path, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, root, path string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

func TestApplyRollsBackWhenAFollowUpFails(t *testing.T) {
	root := t.TempDir()
	write(t, root, "edit.txt", "old")
	write(t, root, "gen/kept.txt", "generated")
	p := &Plan{
		Creates:  []Create{{Path: "dir/new.txt", Content: []byte("new")}},
		Modifies: []Modify{{Path: "edit.txt", Content: []byte("changed")}},
		Then: [][]string{
			{"sh", "-c", "echo junk > gen/kept.txt; echo x > gen/stray.txt; echo x > absent.txt"},
			{"sh", "-c", "echo boom; exit 3"},
		},
		Snapshot: []string{"gen", "absent.txt"},
	}
	err := p.Apply(t.Context(), root, Options{RunThen: true})
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("Apply error = %v; want the failing command's output and a rollback notice", err)
	}
	if _, ok := content(t, root, "dir/new.txt"); ok {
		t.Error("created file was not removed")
	}
	if got, _ := content(t, root, "edit.txt"); got != "old" {
		t.Errorf("modified file = %q, want restored %q", got, "old")
	}
	if got, _ := content(t, root, "gen/kept.txt"); got != "generated" {
		t.Errorf("snapshotted file = %q, want restored", got)
	}
	for _, p := range []string{"gen/stray.txt", "absent.txt"} {
		if _, ok := content(t, root, p); ok {
			t.Errorf("%s (created by the follow-up command) was not removed", p)
		}
	}
}

func TestApplyRefusesExistingFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "mine")
	p := &Plan{Creates: []Create{{Path: "b.txt", Content: []byte("b")}, {Path: "a.txt", Content: []byte("a")}}}
	err := p.Apply(t.Context(), root, Options{})
	if err == nil || !strings.Contains(err.Error(), "a.txt already exists") {
		t.Fatalf("Apply error = %v", err)
	}
	if got, _ := content(t, root, "a.txt"); got != "mine" {
		t.Error("existing file was overwritten")
	}
	if _, ok := content(t, root, "b.txt"); ok {
		t.Error("b.txt was written although the plan was refused")
	}
}

func TestDeletesAreRestoredOnRollback(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/b/gone.txt", "sample")
	write(t, root, "keep/x.txt", "x")
	write(t, root, "keep/also.txt", "y")
	p := &Plan{
		Deletes:  []string{"a/b/gone.txt", "keep/x.txt"},
		Then:     [][]string{{"sh", "-c", "echo boom; exit 3"}},
		FailHint: "custom hint",
	}
	err := p.Apply(t.Context(), root, Options{RunThen: true})
	if err == nil || !strings.Contains(err.Error(), "custom hint") || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("Apply error = %v; want the custom hint and a rollback notice", err)
	}
	for path, want := range map[string]string{"a/b/gone.txt": "sample", "keep/x.txt": "x"} {
		if got, _ := content(t, root, path); got != want {
			t.Errorf("deleted %s = %q, want it restored", path, got)
		}
	}

	if err := p.Apply(t.Context(), root, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "a")); !os.IsNotExist(err) {
		t.Errorf("directories emptied by the deletes remain: %v", err)
	}
	if _, ok := content(t, root, "keep/also.txt"); !ok {
		t.Error("a file next to a deleted one was removed")
	}
}

// TestApplyJudgesAFailureByThePreCheck covers the four outcomes of a
// follow-up command that also ran on the unmodified tree (Plan.PreCheck).
func TestApplyJudgesAFailureByThePreCheck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		script   string // the follow-up command, run before and after writing
		wantErr  []string
		wantKept bool
	}{{
		name:     "broken before, fixed by the written files",
		script:   "test -f dir/new.txt", // like code that uses the job before it is generated
		wantKept: true,
	}, {
		name:    "passed before, broken by the written files",
		script:  "if test -f dir/new.txt; then echo dir/new.txt: clash; exit 1; fi",
		wantErr: []string{"clash", "passed on the tree before", "generator bug", "rolled back"},
	}, {
		name:     "broken before and after, not in the written files",
		script:   "echo service.go: unknown field NoteID; exit 1",
		wantErr:  []string{"already broken", "unknown field NoteID", "KEPT", "created  dir/new.txt", "modified edit.txt", "sh -c"},
		wantKept: true,
	}, {
		name:    "broken before and after, also in the written files",
		script:  "echo service.go: broken; if test -f dir/new.txt; then echo dir/new.txt: bad; fi; exit 1",
		wantErr: []string{"the tree was already broken", "service.go: broken", "dir/new.txt: bad", "Fix the tree first", "rolled back"},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "edit.txt", "old")
			cmd := []string{"sh", "-c", tc.script}
			p := &Plan{
				Creates:  []Create{{Path: "dir/new.txt", Content: []byte("new")}},
				Modifies: []Modify{{Path: "edit.txt", Content: []byte("changed")}},
				Then:     [][]string{cmd},
				PreCheck: [][]string{cmd},
			}
			err := p.Apply(t.Context(), root, Options{RunThen: true})
			switch {
			case len(tc.wantErr) == 0 && err != nil:
				t.Fatalf("Apply: %v", err)
			case len(tc.wantErr) > 0 && err == nil:
				t.Fatal("Apply succeeded; want an error")
			case err != nil:
				for _, w := range tc.wantErr {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error does not contain %q:\n%v", w, err)
					}
				}
				if got := errors.Is(err, ErrKeptBroken); got != tc.wantKept {
					t.Errorf("errors.Is(err, ErrKeptBroken) = %v, want %v", got, tc.wantKept)
				}
			}
			_, created := content(t, root, "dir/new.txt")
			edited, _ := content(t, root, "edit.txt")
			if created != tc.wantKept || (edited == "changed") != tc.wantKept {
				t.Errorf("created file present = %v, edit.txt = %q; want the files kept = %v", created, edited, tc.wantKept)
			}
		})
	}
}

func TestApplyNotesATreeFixedByGeneration(t *testing.T) {
	root := t.TempDir()
	cmd := []string{"sh", "-c", "test -f new.txt"}
	p := &Plan{Creates: []Create{{Path: "new.txt"}}, Then: [][]string{cmd}, PreCheck: [][]string{cmd}}
	var out strings.Builder
	if err := p.Apply(t.Context(), root, Options{RunThen: true, Stdout: &out, Stderr: &out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "did not build before generation; it builds now") {
		t.Errorf("output = %q; want the note that generation fixed the tree", out.String())
	}
}
