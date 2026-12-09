package samples

import (
	"bytes"
	"errors"
	"flag"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

var update = flag.Bool("update", false, "rewrite samples.sum from the working tree")

// repo returns the repository root, skipping the test in a tree whose
// samples were removed (the manifest describes the template's samples).
func repo(t *testing.T) string {
	t.Helper()
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	if !Present(root) {
		t.Skip("the samples were removed from this tree (gen remove-samples); the manifest only describes the template")
	}
	return root
}

// template is repo, further skipping in a tree that has a resource, job or
// cron besides the samples (an application built on the template, or a
// make test-gen copy): there, code that names a sample is the application's
// own, and these checks of the template's manifest would only be noise. The
// wiring at the gen:insert markers tells: every handler.Deps service and
// every job and cron registration must be a manifest line. A sample added
// to the template without its wiring in Lines also skips here, but make
// test-remove-samples (make ci) then fails: it requires that no resource,
// job or cron is left after the removal.
func template(t *testing.T) string {
	t.Helper()
	root := repo(t)
	listed := map[string]bool{}
	for _, l := range Lines {
		listed[strings.Join(strings.Fields(l.Line), " ")] = true
	}
	wiring := []struct {
		file string
		re   *regexp.Regexp
	}{
		{"internal/handler/server.go", regexp.MustCompile(`^\s*\w+Service\s+\*service\.\w+Service\s*$`)},
		{"internal/app/jobs.go", regexp.MustCompile(`^\s*job\.Register\(`)},
		{"internal/app/cron.go", regexp.MustCompile(`^\s*r\.Register\(`)},
	}
	for _, w := range wiring {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(w.file)))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(raw), "\n") {
			if w.re.MatchString(line) && !listed[strings.Join(strings.Fields(line), " ")] {
				t.Skipf("%s: %q is not a sample's wiring: this tree has resources, jobs or crons besides the samples, and these tests only check the template's own manifest", w.file, strings.TrimSpace(line))
			}
		}
	}
	return root
}

// TestSum: samples.sum holds the checksum of every sample file as it is in
// the template, so remove-samples can tell an untouched sample from one
// someone built on.
func TestSum(t *testing.T) {
	root := repo(t)
	got, err := FormatSum(root)
	if err != nil {
		t.Fatalf("%v\nA file listed in manifest.go (Files) is missing: remove it from the list, or restore it.", err)
	}
	if *update {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(SumFile)), got, 0o644); err != nil {
			t.Fatal(err)
		}
		writeExamples(t, root) // the copies in docs/examples (TestExamples)
		return
	}
	if string(got) != sumData {
		t.Fatalf("%s is out of date: a sample file changed (or the list in manifest.go did). If the change is intended, run:\n\n"+
			"\tgo test ./tools/gen/internal/samples -run TestSum -update\n\ndiff (want = working tree):\n%s", SumFile, lineDiff(sumData, string(got)))
	}
}

func lineDiff(have, want string) string {
	h, w := strings.Split(have, "\n"), strings.Split(want, "\n")
	var b strings.Builder
	for _, l := range h {
		if l != "" && !slices.Contains(w, l) {
			b.WriteString("- " + l + "\n")
		}
	}
	for _, l := range w {
		if l != "" && !slices.Contains(h, l) {
			b.WriteString("+ " + l + "\n")
		}
	}
	return b.String()
}

// sampleWord matches a file name that looks like it belongs to a sample:
// one of its _-separated words is a sample's name.
var sampleWord = regexp.MustCompile(`(^|_)(notes?|bookmarks?|cleanup|index_note)(_|$)`)

// unrelated are files whose name looks like a sample's but which are not.
var unrelated = map[string]string{
	"tools/gen/internal/dynamogen/testdata/specs/db/dynamo/notes_list.yaml":              "the dynamo generator's own test fixture",
	"tools/gen/internal/dynamogen/testdata/golden/internal/gen/dynamo/notes_list.gen.go": "the dynamo generator's own test fixture",
	"tools/lint/pgaccess/testdata/src/example.com/app/internal/repository/pg/note.go":    "the pgaccess analyzer's own test data",
	"tools/lint/sqlcorder/testdata/inorder/notes.sql.go":                                 "the sqlcorder check's own test data",
	"tools/lint/sqlcorder/testdata/outoforder/notes.sql.go":                              "the sqlcorder check's own test data",
}

// TestEverySampleFileIsListed fails when a file is added to a sample (a
// new extension file, test or migration) without being listed in the
// manifest, so remove-samples cannot leave it behind.
func TestEverySampleFileIsListed(t *testing.T) {
	root := template(t)
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	listed := func(f string) bool {
		if slices.Contains(Files, f) {
			return true
		}
		for _, x := range TemplateOnly {
			if f == x.Path || strings.HasPrefix(f, x.Path+"/") {
				return true
			}
		}
		return false
	}
	for _, f := range files {
		if strings.HasPrefix(f, "internal/gen/") || strings.HasSuffix(f, ".md") {
			continue // regenerated by make generate; docs use sample blocks
		}
		if strings.HasPrefix(f, ExamplesDir+"/") {
			continue // copies of samples that remove-samples keeps (TestExamplesDir)
		}
		base := stem(f)
		if !sampleWord.MatchString(base) || listed(f) || unrelated[f] != "" {
			continue
		}
		t.Errorf("%s looks like part of a sample (%s) but tools/gen/internal/samples/manifest.go does not list it: "+
			"add it to Files (and run go test ./tools/gen/internal/samples -run TestSum -update), "+
			"or to `unrelated` in samples_test.go with the reason", f, strings.Join(Names, ", "))
	}
	for f := range unrelated {
		if !slices.Contains(files, f) {
			t.Errorf("unrelated lists %s, which does not exist; remove the entry", f)
		}
	}
}

// stem returns the file name without directory, extensions and _test.
func stem(f string) string {
	base := filepath.Base(f)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	return strings.TrimSuffix(base, "_test")
}

// After the removal, no code outside the allow-list below may refer to a
// sample: an identifier like NoteService or domain.Bookmark, or a string
// like "/notes" or "index_note". In Go files only identifiers and string
// literals count (comments may use the samples as examples). tools/ is
// not scanned: the generators and linters use the samples' names in
// examples, fixtures and test data (their template-only parts are in
// TemplateOnly), and *.md files are handled by the sample blocks.
var (
	sampleIdent  = regexp.MustCompile(`^(Notes?|Bookmarks?)([A-Z0-9]\w*)?$|^(Get|List|Create|Update|Delete)(Notes?|Bookmarks?)([A-Z0-9]\w*)?$|^IndexNote|NotesRetention|^new(Note|Bookmark)`)
	sampleString = regexp.MustCompile(`^/(notes|bookmarks)\b|^(index_note|cleanup|NOTES_RETENTION|notes|bookmarks|note_index)$`)
	sampleText   = regexp.MustCompile(`NOTES_RETENTION|note_index|index_note|/notes\b|/bookmarks\b`)
	// referenceOK lists files that mention a sample's name on purpose.
	referenceOK = map[string]string{
		"internal/platform/lambdahttp/lambdahttp_test.go": "arbitrary request paths for the adapter's path handling",
		"internal/platform/lambdaevent/scheduler_test.go": "an arbitrary cron name for the adapter",
		"internal/handler/cron/cron_test.go":              "an arbitrary cron name for the registry",
		"infra/stack_test.go":                             "arbitrary names for the naming helpers and input validation",
		"internal/platform/awsclient/awsclient_test.go":   "an arbitrary table name",
		"internal/platform/ddb/ddb_test.go":               "an arbitrary table name",
		"internal/platform/sqlstmt/sqlstmt_test.go":       "an arbitrary table name in SQL statements",
	}
)

func TestNoReferenceLeft(t *testing.T) {
	root := template(t)
	p, err := Build(root)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	after := map[string][]byte{}
	for _, m := range p.Modifies {
		after[m.Path] = m.Content
	}
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if slices.Contains(p.Deletes, f) || referenceOK[f] != "" || strings.HasPrefix(f, "tools/") ||
			strings.HasPrefix(f, "internal/gen/") || f == "infra/tables_gen.go" || strings.HasPrefix(f, "docs/") ||
			strings.HasSuffix(f, ".md") || strings.Contains(f, "/node_modules/") {
			continue
		}
		src, ok := after[f]
		if !ok {
			if src, err = os.ReadFile(filepath.Join(root, f)); err != nil {
				t.Fatal(err)
			}
		}
		for _, hit := range references(f, src) {
			t.Errorf("%s still refers to a sample after the removal: %s\n"+
				"Move sample-specific code into a sample's own file (listed in manifest.go Files), make it independent of the samples, "+
				"or add an edit to manifest.go; if the mention is not about the samples, add the file to referenceOK in samples_test.go", f, hit)
		}
	}
	for f := range referenceOK {
		if !slices.Contains(files, f) {
			t.Errorf("referenceOK lists %s, which does not exist; remove the entry", f)
		}
	}
}

// references returns the sample references in src.
func references(name string, src []byte) []string {
	var out []string
	if !strings.HasSuffix(name, ".go") {
		for i, l := range strings.Split(string(src), "\n") {
			if sampleText.MatchString(l) {
				out = append(out, "line "+strconv.Itoa(i+1)+": "+strings.TrimSpace(l))
			}
		}
		return out
	}
	fset := token.NewFileSet()
	file := fset.AddFile(name, -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, 0)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		switch tok {
		case token.IDENT:
			if sampleIdent.MatchString(lit) {
				out = append(out, fset.Position(pos).String()+": "+lit)
			}
		case token.STRING:
			if v, err := strconv.Unquote(lit); err == nil && sampleString.MatchString(v) {
				out = append(out, fset.Position(pos).String()+": "+lit)
			}
		default: // only identifiers and strings can name a sample
		}
	}
}

// TestRefusesWhatIsNotTheTemplate: a modified sample, a half-removed
// sample and edited wiring are all refused with the reason, and a tree
// without samples is "already removed".
func TestRefusesWhatIsNotTheTemplate(t *testing.T) {
	root := template(t)
	copyOf := func(t *testing.T) string {
		dst := t.TempDir()
		if err := scratch.Copy(root, dst); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	appendTo := func(t *testing.T, dir, f, s string) {
		p := filepath.Join(dir, filepath.FromSlash(f))
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, append(b, s...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wantRefusal := func(t *testing.T, dir string, parts ...string) {
		t.Helper()
		_, err := Build(dir)
		if err == nil || errors.Is(err, ErrAlreadyRemoved) {
			t.Fatalf("Build = %v, want a refusal", err)
		}
		for _, p := range append(parts, "nothing was removed") {
			if !strings.Contains(err.Error(), p) {
				t.Errorf("error does not mention %q:\n%v", p, err)
			}
		}
	}

	t.Run("modified sample", func(t *testing.T) {
		dir := copyOf(t)
		appendTo(t, dir, "internal/service/note.go", "\n// my change\n")
		wantRefusal(t, dir, "modified since the template", "internal/service/note.go")
	})
	t.Run("half removed", func(t *testing.T) {
		dir := copyOf(t)
		if err := os.Remove(filepath.Join(dir, "internal", "handler", "bookmark.go")); err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, dir, "missing", "internal/handler/bookmark.go")
	})
	t.Run("edited wiring", func(t *testing.T) {
		dir := copyOf(t)
		p := filepath.Join(dir, "internal", "app", "jobs.go")
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		b = bytes.Replace(b, []byte("\tjob.Register(r, job.IndexNote(s.NoteService))\n\t// gen:insert:app-jobs"), []byte("\t// gen:insert:app-jobs"), 1)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, dir, `internal/app/jobs.go: line "job.Register(r, job.IndexNote(s.NoteService))" not found`)
	})
	t.Run("removed, then run again", func(t *testing.T) {
		dir := copyOf(t)
		p, err := Build(dir)
		if err != nil {
			t.Fatal(err)
		}
		// Without the follow-up commands (make generate, ...): only the
		// files matter here.
		if err := p.Apply(t.Context(), dir, plan.Options{}); err != nil {
			t.Fatal(err)
		}
		if Present(dir) {
			t.Fatal("Present after the removal")
		}
		if _, err := Build(dir); !errors.Is(err, ErrAlreadyRemoved) {
			t.Fatalf("second Build = %v, want ErrAlreadyRemoved", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "tools", "gen", "roundtrip")); !os.IsNotExist(err) {
			t.Errorf("tools/gen/roundtrip remains: %v", err)
		}
	})
}

func TestDropBlocks(t *testing.T) {
	src := "a\n\n<!-- sample -->\nx\n<!-- /sample -->\n\nb\n<!-- sample -->\ny\n<!-- /sample -->\nc\n"
	got, n, err := DropBlocks([]byte(src))
	if err != nil || n != 2 || string(got) != "a\n\nb\nc\n" {
		t.Fatalf("DropBlocks = %q, %d, %v", got, n, err)
	}
	for _, bad := range []string{"<!-- sample -->\nx\n", "x\n<!-- /sample -->\n", "<!-- sample -->\n<!-- sample -->\n<!-- /sample -->\n"} {
		if _, _, err := DropBlocks([]byte(bad)); err == nil {
			t.Errorf("DropBlocks(%q) = nil error", bad)
		}
	}
}

func TestDropLine(t *testing.T) {
	src := "type S struct {\n\tA     int\n\tLonger string\n\t// A int\n}\n"
	got, n := dropLine([]byte(src), "A int")
	if n != 1 || string(got) != "type S struct {\n\tLonger string\n\t// A int\n}\n" {
		t.Fatalf("dropLine = %q, %d", got, n)
	}
}
