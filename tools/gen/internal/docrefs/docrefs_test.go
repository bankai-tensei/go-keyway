package docrefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
)

// TestReferencesResolve: every reference to AGENTS.md or docs/agents/*.md
// in the repository (code, messages, templates, test data, documents)
// names an existing file and heading, no section numbers are left, and
// every Markdown link leads to an existing file and heading. It runs in
// the template and after gen remove-samples.
func TestReferencesResolve(t *testing.T) {
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	files, err := scratch.Files(root)
	if err != nil {
		t.Fatal(err)
	}
	problems, err := Check(root, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
	if len(problems) > 0 {
		t.Log("Fix the reference, or the heading it names (rules: AGENTS.md 「文書への参照の書き方」).")
	}
}

func TestSlug(t *testing.T) {
	for h, want := range map[string]string{
		"pg と dynamo の選び方":                              "pg-と-dynamo-の選び方",
		"テストの入力（`internal/service/servicetest/<r>.go`）": "テストの入力internalserviceservicetestrgo",
		"409 の理由":                  "409-の理由",
		"index_note と cleanup の競合": "index_note-と-cleanup-の競合",
		"TxRunner.Run":             "txrunnerrun",
		"ローカルか AWS か":              "ローカルか-aws-か",
		"AWS 上で確かめたこと・まだ確かめていないこと": "aws-上で確かめたことまだ確かめていないこと",
		".env の読み方": "env-の読み方",
	} {
		if got := Slug(strings.ReplaceAll(h, "`", "")); got != want {
			t.Errorf("Slug(%q) = %q, want %q", h, got, want)
		}
	}
}

// TestCheck: each kind of broken reference is reported, and good ones are
// not.
func TestCheck(t *testing.T) {
	root := t.TempDir()
	write := func(f, s string) {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md", "# AGENTS.md\n\n## 作業の進め方\n\nSee [gen](docs/agents/gen.md#命名規約) and [bad](docs/agents/gen.md#無い見出し) and [gone](docs/agents/"+"gone.md).\n\n```yaml\n# not a heading\n```\n")
	write("docs/agents/gen.md", "# ジェネレータ\n\n## 命名規約\n\n## `gen resource`\n\n[up](../../AGENTS.md#作業の進め方)\n\n## 命名規約\n")
	write("tools/x.go", "package x\n\n// See docs/agents/gen.md 「gen resource」 and AGENTS.md 「作業の進め方」.\n"+
		"// Bad: docs/agents/gen.md "+"「無い」, docs/agents/"+"none.md, AGENTS.md \u00a712.\n")
	files := []string{"AGENTS.md", "docs/agents/gen.md", "tools/x.go"}
	problems, err := Check(root, files)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range problems {
		got = append(got, p.String())
	}
	want := []string{
		`docs/agents/gen.md:9: heading "命名規約" repeats the one on line 3`,
		"AGENTS.md:5: docs/agents/" + "gone.md does not exist",
		"AGENTS.md:5: link to docs/agents/gen.md#無い見出し: docs/agents/gen.md has no heading with the anchor #無い見出し",
		"AGENTS.md:5: link to docs/agents/" + "gone.md: docs/agents/" + "gone.md does not exist",
		"tools/x.go:4: refers to a section by number",
		`tools/x.go:4: docs/agents/gen.md has no heading "` + `無い"`,
		"tools/x.go:4: docs/agents/" + "none.md does not exist",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d = %q, want prefix %q", i, got[i], want[i])
		}
	}
}
