package yamlfmt_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

const messy = `# top comment
openapi:   3.0.3
info: {title: x, version: "1"}   # trailing comment
paths:
    /b:
        get:
            responses:
                "200":
                    description: ok
    # comment before /a
    /a:
        get:
            tags: [one, two]
            description: |
                multi
                line
`

func TestFormatIsIdempotentAndPreservesOrderAndComments(t *testing.T) {
	once, err := yamlfmt.Format([]byte(messy))
	if err != nil {
		t.Fatal(err)
	}
	twice, err := yamlfmt.Format(once)
	if err != nil {
		t.Fatal(err)
	}
	if string(once) != string(twice) {
		t.Fatalf("not idempotent:\n--- once\n%s\n--- twice\n%s", once, twice)
	}
	s := string(once)
	for _, want := range []string{"# top comment", "# trailing comment", "# comment before /a", `"200":`, "  /b:\n    get:"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Index(s, "/b:") > strings.Index(s, "/a:") {
		t.Errorf("key order not preserved:\n%s", s)
	}
}

// The committed spec must already be canonical (make generate would
// otherwise produce a diff in CI).
func TestRepositorySpecIsCanonical(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "api", "openapi.yaml")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := yamlfmt.Format(src)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(src) {
		t.Fatal("api/openapi.yaml is not canonical; run `go run ./tools/gen fmt`")
	}
}

func TestFormatRejectsInvalidYAML(t *testing.T) {
	if _, err := yamlfmt.Format([]byte("a: [unclosed")); err == nil {
		t.Fatal("want error")
	}
}
