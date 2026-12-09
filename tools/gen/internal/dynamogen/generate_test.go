package dynamogen

import (
	"bytes"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/golden* from the current generator")

// copyTree copies src into dst.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// readTree returns every file under dir by slash path.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)], err = os.ReadFile(p)
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return out
}

// newRoot makes a throwaway repository root holding the given specs.
func newRoot(t *testing.T, specs string) string {
	t.Helper()
	root := t.TempDir()
	if specs != "" {
		copyTree(t, specs, root)
	}
	if err := os.MkdirAll(filepath.Join(root, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

// outputs returns the generated files under root.
func outputs(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for p, b := range readTree(t, filepath.Join(root, GenDir)) {
		out[GenDir+"/"+p] = b
	}
	if b, err := os.ReadFile(filepath.Join(root, InfraFile)); err == nil {
		out[InfraFile] = b
	}
	return out
}

func checkGolden(t *testing.T, golden string, got map[string][]byte) {
	t.Helper()
	if *update {
		if err := os.RemoveAll(golden); err != nil {
			t.Fatal(err)
		}
		for p, b := range got {
			full := filepath.Join(golden, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	want := readTree(t, golden)
	for p := range want {
		if _, ok := got[p]; !ok {
			t.Errorf("%s: in %s but not generated", p, golden)
		}
	}
	for p, b := range got {
		w, ok := want[p]
		switch {
		case !ok:
			t.Errorf("%s: generated but not in %s (run go test ./tools/gen/internal/dynamogen -update)", p, golden)
		case !bytes.Equal(w, b):
			t.Errorf("%s differs from %s (run go test ./tools/gen/internal/dynamogen -update and review the diff)", p, golden)
		}
	}
}

func TestGolden(t *testing.T) {
	root := newRoot(t, filepath.Join("testdata", "specs"))
	if _, err := Generate(root); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, filepath.Join("testdata", "golden"), outputs(t, root))
}

func TestGoldenNoTables(t *testing.T) {
	root := newRoot(t, "")
	if _, err := Generate(root); err != nil {
		t.Fatal(err)
	}
	checkGolden(t, filepath.Join("testdata", "golden_empty"), outputs(t, root))
}

func TestRegenerateIsStableAndRemovesStaleFiles(t *testing.T) {
	root := newRoot(t, filepath.Join("testdata", "specs"))
	first, err := Generate(root)
	if err != nil {
		t.Fatal(err)
	}
	wantWritten := []string{InfraFile, IndexFile, GenDir + "/notes_list.gen.go", GenDir + "/widgets.gen.go"}
	if !slices.Equal(first.Written, wantWritten) {
		t.Errorf("first run wrote %v, want %v", first.Written, wantWritten)
	}

	second, err := Generate(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Written)+len(second.Removed) != 0 {
		t.Errorf("second run changed %+v; generation must be deterministic", second)
	}

	// Deleting a declaration removes its generated file; a stray file in
	// the generated package is removed too.
	if err := os.Remove(filepath.Join(root, SpecDir, "widgets.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, GenDir, "stray.go"), []byte("package dynamo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	third, err := Generate(root)
	if err != nil {
		t.Fatal(err)
	}
	wantRemoved := []string{GenDir + "/stray.go", GenDir + "/widgets.gen.go"}
	if !slices.Equal(third.Removed, wantRemoved) {
		t.Errorf("removed %v, want %v", third.Removed, wantRemoved)
	}
	if !slices.Equal(third.Written, []string{InfraFile, IndexFile}) {
		t.Errorf("wrote %v, want the infra and index files", third.Written)
	}
}

func TestInvalidSpecWritesNothing(t *testing.T) {
	root := newRoot(t, filepath.Join("testdata", "specs"))
	bad := filepath.Join(root, SpecDir, "broken.yaml")
	if err := os.WriteFile(bad, []byte("table: broken\nattributes: {id: uuid}\nkey: {pk: nope}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Generate(root)
	if err == nil || !strings.Contains(err.Error(), "db/dynamo/broken.yaml:3: key.pk") {
		t.Fatalf("Generate = %v, want an error naming db/dynamo/broken.yaml:3: key.pk", err)
	}
	if got := outputs(t, root); len(got) != 0 {
		t.Errorf("wrote %d files despite the invalid spec", len(got))
	}
}

// TestGoldenCompiles type-checks the golden output: the generated package
// against the real internal/platform/ddb, and tables_gen.go against a copy
// of infra/. The repository's own generated code is compiled by every
// build; this covers the types and shapes bookmarks does not use.
func TestGoldenCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go vet")
	}
	pkg := "./" + filepath.ToSlash(filepath.Join("testdata", "golden", GenDir))
	if out, err := exec.Command("go", "vet", pkg).CombinedOutput(); err != nil {
		t.Errorf("go vet %s: %v\n%s", pkg, err, out)
	}

	infra := filepath.Join("..", "..", "..", "..", "infra")
	dir := t.TempDir()
	for _, f := range []string{"go.mod", "go.sum", "stack.go", "main.go"} {
		b, err := os.ReadFile(filepath.Join(infra, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join("testdata", "golden", filepath.FromSlash(InfraFile)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tables_gen.go"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "vet", ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("go vet (infra with golden tables_gen.go): %v\n%s", err, out)
	}
}
