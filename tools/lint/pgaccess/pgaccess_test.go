package pgaccess_test

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/bankai-tensei/go-keyway/tools/lint/pgaccess"
)

func TestPgAccess(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), pgaccess.Analyzer,
		"example.com/app/internal/repository/pg",
	)
}

// recorder collects analysistest's errors instead of failing.
type recorder struct{ errs []string }

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

// TestFailsWithoutDB: if internal/repository/pg no longer has the DB type
// the analyzer knows (here under a renamed module, which is still
// recognised), the analyzer fails rather than silently checking nothing.
func TestFailsWithoutDB(t *testing.T) {
	r := &recorder{}
	analysistest.Run(r, analysistest.TestData(), pgaccess.Analyzer, "example.com/acme/internal/repository/pg")
	got := strings.Join(r.errs, "\n")
	if !strings.Contains(got, "has no struct type DB with a *pgxpool.Pool field") {
		t.Fatalf("want the analyzer to fail on a package without DB; analysistest reported:\n%s", got)
	}
}
