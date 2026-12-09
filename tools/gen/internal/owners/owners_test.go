package owners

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

func resourceFiles(singular, plural, goName string) map[string]string {
	return map[string]string{
		HarnessDir + "/" + singular + ".go":          "package contracttest\n\nfunc " + goName + "Harness() {}\n",
		"internal/handler/" + singular + ".go":       "package handler\n\n// " + goName + "Handler serves /" + plural + ".\ntype " + goName + "Handler struct{}\n",
		"internal/service/" + singular + ".go":       "package service\n\ntype " + goName + "Service struct{}\n\nfunc (s *" + goName + "Service) Get() {}\n",
		"internal/repository/pg/" + singular + ".go": "package pg\n\ntype " + goName + "Repository struct{}\n\nfunc (r *" + goName + "Repository) Get() {}\n",
	}
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func TestExistingAndOwner(t *testing.T) {
	root := writeTree(t, merge(resourceFiles("loan", "loans", "Loan"), resourceFiles("loan_notice", "loan_notices", "LoanNotice"),
		map[string]string{HarnessDir + "/suite.go": "package contracttest\n\nfunc RunCRUD() {}\n"}))
	rs, err := Existing(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0] != (Resource{"loan", "loans", "Loan"}) || rs[1] != (Resource{"loan_notice", "loan_notices", "LoanNotice"}) {
		t.Fatalf("Existing = %+v", rs)
	}
	for base, want := range map[string]string{
		"loan": "loan", "loan_lending": "loan", "loans_x": "loan", "loan_notice": "loan_notice",
		"loan_notice_digest": "loan_notice", "loan_notices": "loan_notice", "loaned": "",
	} {
		r, _, ok := Owner(base, rs)
		if got := map[bool]string{true: r.Singular}[ok]; got != want {
			t.Errorf("Owner(%q) = %q, want %q", base, got, want)
		}
	}
}

// Resource loan_notices exists; a loans extension with topic "notice..."
// is named like loan_notices' files: gen check reports it.
func TestMisplaced(t *testing.T) {
	root := writeTree(t, merge(resourceFiles("loan", "loans", "Loan"), resourceFiles("loan_notice", "loan_notices", "LoanNotice"), map[string]string{
		"internal/service/loan_notice_overdue.go": "package service\n\nfunc (s *LoanService) NoticeOverdue() {}\nfunc (s *LoanService) Other() {}\n",
		"internal/repository/pg/loan_notice_x.go": "package pg\n\nfunc (r *LoanRepository) X() {}\n",
		// Correct: a loans extension named for loans, a loan_notices extension.
		"internal/service/loan_lending.go":       "package service\n\nfunc (s *LoanService) Lend() {}\n",
		"internal/service/loan_notice_digest.go": "package service\n\nfunc (s *LoanNoticeService) Digest() {}\n",
		// Types that are not a resource's Service/Repository/Handler.
		"internal/repository/pg/loan_index.go": "package pg\n\ntype LoanIndexRepository struct{}\n\nfunc (r *LoanIndexRepository) Put() {}\n",
	}))
	got, err := Misplaced(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"internal/repository/pg/loan_notice_x.go: declares methods of LoanRepository (resource loans), but its name puts it in resource loan_notices",
		"internal/service/loan_notice_overdue.go: declares methods of LoanService (resource loans), but its name puts it in resource loan_notices",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) || !strings.Contains(got[i], "Rename it loan_<topic>.go") {
			t.Errorf("problem %d:\n got  %s\n want %s... Rename it loan_<topic>.go ...", i, got[i], want[i])
		}
	}
}

// Only loans exists, with extensions whose topic starts with "notice":
// creating loan_notices would take them over or collide with them.
func TestCaptured(t *testing.T) {
	root := writeTree(t, merge(resourceFiles("loan", "loans", "Loan"), map[string]string{
		"internal/service/loan_notice.go":        "package service\n",
		"internal/service/loan_notice_x_test.go": "package service\n",
		"db/queries/loan_notice_x.sql":           "-- name: X :exec\n",
		"internal/service/loan_lending.go":       "package service\n",
	}))
	own := []string{"internal/service/loan_notice.go", "internal/handler/loan_notice.go"}
	got, err := Captured(root, "loan_notice", "loan_notices", own)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"db/queries/loan_notice_x.sql is a hand-written extension of resource loans (topic \"notice_x\") today, but resource loan_notices would take it over",
		"internal/service/loan_notice.go already exists as a hand-written extension of resource loans (topic \"notice\"), and resource loan_notices needs this name",
		"internal/service/loan_notice_x_test.go is a hand-written extension of resource loans (topic \"notice_x\") today",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d:\n got  %s\n want %s...", i, got[i], want[i])
		}
	}
	// A shorter new name never takes over: resource loans after loan_notices.
	root = writeTree(t, merge(resourceFiles("loan_notice", "loan_notices", "LoanNotice"), map[string]string{
		"internal/service/loan_notice_digest.go": "package service\n",
	}))
	if got, err := Captured(root, "loan", "loans", nil); err != nil || len(got) != 0 {
		t.Fatalf("loans after loan_notices: %q, %v", got, err)
	}
}
