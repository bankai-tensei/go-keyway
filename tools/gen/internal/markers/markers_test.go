package markers_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/markers"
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

// validTree has every registered marker exactly once.
func validTree() map[string]string {
	files := map[string]string{}
	for _, m := range markers.All {
		files[m.File] += "\t" + m.Comment() + "\n"
	}
	return files
}

func TestCheck(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		problems, err := markers.Check(writeTree(t, validTree()))
		if err != nil || len(problems) != 0 {
			t.Fatalf("problems = %v, err = %v", problems, err)
		}
	})
	t.Run("missing, duplicated, misplaced and unknown markers", func(t *testing.T) {
		files := validTree()
		m0, m1, m2 := markers.All[0], markers.All[1], markers.All[3]
		files[m0.File] = strings.Replace(files[m0.File], m0.Comment()+"\n", "", 1) // missing
		files[m1.File] += m1.Comment() + "\n"                                      // duplicated
		files[m2.File] = strings.Replace(files[m2.File], m2.Comment()+"\n", "", 1)
		files["internal/other.go"] = m2.Comment() + "\n// gen:insert:bogus\n"   // misplaced + unknown
		files["infra/node_modules/x/ignored.go"] = "// gen:insert:also-bogus\n" // dependencies: ignored
		problems, err := markers.Check(writeTree(t, files))
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(problems, "\n")
		for _, want := range []string{m0.Name + "\" missing", m1.Name + "\" appears 2 times", m2.Name + "\" is in internal/other.go", "unknown marker \"// gen:insert:bogus\""} {
			if !strings.Contains(joined, want) {
				t.Errorf("problems lack %q:\n%s", want, joined)
			}
		}
		if len(problems) != 4 {
			t.Errorf("got %d problems, want 4:\n%s", len(problems), joined)
		}
	})
}

func TestRepositoryMarkers(t *testing.T) {
	problems, err := markers.Check(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 0 {
		t.Fatalf("repository markers:\n%s", strings.Join(problems, "\n"))
	}
}
