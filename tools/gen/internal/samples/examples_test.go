package samples

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// writeExamples rewrites every copy in ExamplesDir from its sample (go test
// -update, with samples.sum).
func writeExamples(t *testing.T, root string) {
	t.Helper()
	for _, f := range Examples {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, filepath.FromSlash(ExamplePath(f)))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, ExampleContent(f, src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestExamples: while the samples exist, every copy in docs/examples equals
// its sample, so the copies the documentation points at do not rot.
func TestExamples(t *testing.T) {
	root := repo(t)
	for _, f := range Examples {
		if !slices.Contains(Files, f) {
			t.Errorf("Examples lists %s, which is not a sample file (Files)", f)
		}
	}
	if *update {
		writeExamples(t, root)
		return
	}
	for _, f := range Examples {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ExamplePath(f))))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if !bytes.Equal(got, ExampleContent(f, src)) {
			t.Errorf("%s is not a copy of the sample %s (missing, or one of them changed). If the sample change is intended, run:\n\n"+
				"\tgo test ./tools/gen/internal/samples -run TestSum -update\n\n(it rewrites samples.sum and docs/examples)", ExamplePath(f), f)
		}
	}
}

// TestExamplesDir: docs/examples holds exactly the copies of Examples, with
// or without the samples (gen remove-samples keeps them).
func TestExamplesDir(t *testing.T) {
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, f := range Examples {
		want[ExamplePath(f)] = true
	}
	for _, f := range files {
		if strings.HasPrefix(f, ExamplesDir+"/") && !want[f] {
			t.Errorf("%s is not the copy of a sample listed in Examples (tools/gen/internal/samples/examples.go): list its sample there, or delete it", f)
		}
	}
	for f := range want {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s is missing: run go test ./tools/gen/internal/samples -run TestSum -update in the template (with the samples)", f)
		}
	}
}

// examplePathRe matches a path under docs/examples in prose or code.
var examplePathRe = regexp.MustCompile(`docs/examples/[A-Za-z0-9_./-]*[A-Za-z0-9_]`)

// TestExampleReferencesExist: every docs/examples path that the docs, the
// generators or the linters mention exists, so their pointers to the
// samples' patterns still lead somewhere after gen remove-samples (the
// test runs in both trees).
func TestExampleReferencesExist(t *testing.T) {
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		scan := f == "AGENTS.md" || f == "README.md" || (strings.HasPrefix(f, "docs/agents/") && strings.HasSuffix(f, ".md")) ||
			(strings.HasPrefix(f, "tools/") && (strings.HasSuffix(f, ".go") || strings.HasSuffix(f, ".tmpl")))
		if !scan {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			for _, ref := range examplePathRe.FindAllString(line, -1) {
				n++
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ref))); err != nil {
					t.Errorf("%s:%d refers to %s, which does not exist", f, i+1, ref)
				}
			}
		}
	}
	if n == 0 {
		t.Error("nothing refers to docs/examples: the regexp or the scanned files are wrong")
	}
}

// TestDocsListsEveryBlock: every Markdown file with a <!-- sample --> block
// is in Docs, so remove-samples strips it (a new document with a block
// would otherwise keep text about the samples after the removal).
func TestDocsListsEveryBlock(t *testing.T) {
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f, ".md") || strings.Contains(f, "node_modules/") || slices.Contains(Docs, f) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.TrimSpace(l) == BlockStart {
				t.Errorf("%s has a %s block but is not in Docs (tools/gen/internal/samples/manifest.go): add it, or remove-samples leaves the block behind", f, BlockStart)
				break
			}
		}
	}
}

// TestRewritten: gen rename-module rewrites the samples' imports; the
// checksums and copies follow only for samples that were untouched.
func TestRewritten(t *testing.T) {
	ex := Examples[0] // a sample with a copy
	other := "internal/domain/note.go"
	if slices.Contains(Examples, other) || !slices.Contains(Files, other) || !slices.Contains(Files, ex) {
		t.Fatalf("pick other samples for this test: %s, %s", ex, other)
	}
	oldEx, newEx := []byte("import \"old/internal/domain\"\n"), []byte("import \"new/internal/domain\"\n")
	modified, modifiedNew := []byte("// someone's change\nimport \"old/x\"\n"), []byte("// someone's change\nimport \"new/x\"\n")
	sum := Hash(oldEx) + "  " + ex + "\n" + Hash([]byte("import \"old/x\"\n")) + "  " + other + "\n"
	before := map[string][]byte{ex: oldEx, other: modified}
	after := map[string][]byte{ex: newEx, other: modifiedNew}
	// The copy of ex is renamed with everything else (same imports).
	before[ExamplePath(ex)] = ExampleContent(ex, oldEx)
	after[ExamplePath(ex)] = ExampleContent(ex, newEx)
	read := func(string) ([]byte, error) { return nil, os.ErrNotExist }

	got, err := Rewritten([]byte(sum), before, after, read)
	if err != nil {
		t.Fatal(err)
	}
	want := Hash(newEx) + "  " + ex + "\n" + Hash([]byte("import \"old/x\"\n")) + "  " + other + "\n"
	if string(got[SumFile]) != want {
		t.Errorf("samples.sum:\n got %q\nwant %q (only the untouched sample's checksum changes)", got[SumFile], want)
	}
	if _, ok := got[ExamplePath(ex)]; ok || len(got) != 1 {
		t.Errorf("got %d files, want only samples.sum (the copy is already right)", len(got))
	}

	// gofmt realigned the sample but not its copy: the copy is rewritten.
	after[ExamplePath(ex)] = ExampleContent(ex, oldEx)
	got, err = Rewritten([]byte(sum), before, after, read)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[ExamplePath(ex)], ExampleContent(ex, newEx)) {
		t.Errorf("copy = %q, want the copy of the renamed sample", got[ExamplePath(ex)])
	}
}
