// Package samples is `gen remove-samples`: it removes the template's
// samples (resource notes on pg, resource bookmarks on DynamoDB, job
// index_note, cron cleanup) and what exists only for them, so that an
// application starts from zero resources: the next `gen resource` writes
// migration 000001, and make generate, lint, test, build and synth work
// with no resource, job or cron at all.
//
// What a sample is comes from the manifest (manifest.go), never from
// guessing. Like the generators it validates everything first and writes
// only if every check passes (tools/gen/internal/plan): every sample file
// must exist with exactly the template's content (samples.sum), and every
// line and text to edit must be found. A tree that differs (a sample was
// modified, half-removed by hand, or its wiring edited) is refused with
// the list of differences and left untouched. A tree without any trace of
// the samples is "already removed" (nothing to do, success). After writing
// it runs make generate, go build, go vet (with the contract tag, and
// infra/) and gen check; if one fails, everything is rolled back.
package samples

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

// SumFile is the path of samples.sum, for messages.
const SumFile = "tools/gen/internal/samples/samples.sum"

//go:embed samples.sum
var sumData string

// ErrAlreadyRemoved means the tree has no trace of the samples.
var ErrAlreadyRemoved = errors.New("the samples are already removed (none of their files, wiring or documentation is left); nothing to do")

// Options control Run.
type Options struct {
	DryRun         bool
	Stdout, Stderr io.Writer
}

// Run removes the samples from the tree under root (or prints the plan).
func Run(ctx context.Context, root string, opt Options) error {
	p, err := Build(root)
	if errors.Is(err, ErrAlreadyRemoved) {
		_, _ = fmt.Fprintln(opt.Stdout, "gen remove-samples:", err)
		return nil
	}
	if err != nil {
		return err
	}
	if opt.DryRun {
		p.Print(opt.Stdout)
		_, _ = fmt.Fprintln(opt.Stdout, "dry run: nothing was written")
		return nil
	}
	if err := p.Apply(ctx, root, plan.Options{RunThen: true, Stdout: opt.Stdout, Stderr: opt.Stderr}); err != nil {
		return err
	}
	for _, d := range p.Deletes {
		_, _ = fmt.Fprintln(opt.Stdout, "deleted ", d)
	}
	for _, m := range p.Modifies {
		_, _ = fmt.Fprintln(opt.Stdout, "modified", m.Path)
	}
	for _, c := range p.Creates {
		_, _ = fmt.Fprintln(opt.Stdout, "created ", c.Path)
	}
	_, _ = fmt.Fprintf(opt.Stdout, `gen remove-samples: done; the samples (%s) are removed and the repository builds.
Next: commit, then add your first resource with gen resource (its migration is
000001), and run: make generate && make lint && make test && make test-contract
The samples' job, cron, test double and concurrency test stay readable as
text (not compiled) in %s (docs/agents/template.md 「サンプルの見本」).
`, strings.Join(Names, ", "), ExamplesDir)
	return nil
}

// Build validates the tree and returns the plan that removes the samples,
// ErrAlreadyRemoved, or an error listing every difference from the
// template (nothing is written in either case).
func Build(root string) (*plan.Plan, error) {
	sums, err := parseSum(sumData)
	if err != nil {
		return nil, err
	}
	var (
		present  []string
		missing  []string
		modified []string
		problems []string // edits that do not apply
		applied  int      // edits that do apply
		errs     []error  // the check itself failed
	)
	for _, f := range Files {
		want, ok := sums[f]
		if !ok {
			errs = append(errs, fmt.Errorf("%s has no checksum in %s; run: go test ./tools/gen/internal/samples -run TestSum -update", f, SumFile))
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, f)
		case err != nil:
			errs = append(errs, err)
		case Hash(b) != want:
			present = append(present, f)
			modified = append(modified, f)
		default:
			present = append(present, f)
		}
	}

	// The edited files, in memory.
	content := map[string][]byte{}
	read := func(f string) ([]byte, error) {
		if b, ok := content[f]; ok {
			return b, nil
		}
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		content[f] = b
		return b, nil
	}
	var order []string // edited files, first edit first
	touch := func(f string) {
		if !slices.Contains(order, f) {
			order = append(order, f)
		}
	}

	for _, e := range Lines {
		b, err := read(e.File)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out, n := dropLine(b, e.Line)
		switch n {
		case 1:
			content[e.File] = out
			touch(e.File)
			applied++
		case 0:
			problems = append(problems, fmt.Sprintf("%s: line %q not found", e.File, e.Line))
		default:
			problems = append(problems, fmt.Sprintf("%s: line %q found %d times, want once", e.File, e.Line, n))
		}
	}
	for _, e := range Texts {
		b, err := read(e.File)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		n := bytes.Count(b, []byte(e.Old))
		switch {
		case n == 1 || (n > 1 && e.All):
			content[e.File] = bytes.ReplaceAll(b, []byte(e.Old), []byte(e.New))
			touch(e.File)
			applied++
		case n == 0:
			problems = append(problems, fmt.Sprintf("%s: text not found (%s): %q", e.File, e.Why, firstLine(e.Old)))
		default:
			problems = append(problems, fmt.Sprintf("%s: text found %d times, want once (%s): %q", e.File, n, e.Why, firstLine(e.Old)))
		}
	}
	const spec = "api/openapi.yaml"
	if b, err := read(spec); err != nil {
		errs = append(errs, err)
	} else {
		out, found, notFound, err := dropOpenAPI(b)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", spec, err))
		case found > 0:
			content[spec] = out
			touch(spec)
		}
		applied += found
		for _, k := range notFound {
			problems = append(problems, fmt.Sprintf("%s: %s not found", spec, k))
		}
	}
	for _, d := range Docs {
		b, err := read(d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out, n, err := DropBlocks(b)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", d, err))
		case n == 0:
			problems = append(problems, fmt.Sprintf("%s: no <!-- sample --> block", d))
		default:
			content[d] = out
			touch(d)
			applied++
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	if len(present) == 0 && applied == 0 {
		return nil, ErrAlreadyRemoved
	}
	if len(missing)+len(modified)+len(problems) > 0 {
		return nil, refusal(missing, modified, problems)
	}

	p := &plan.Plan{
		Title: "remove-samples (" + strings.Join(Names, ", ") + ")",
		Then: [][]string{
			{"make", "generate"},
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./..."},
			{"go", "-C", "infra", "vet", "./..."},
			{"go", "run", "./tools/gen", "check"},
		},
		Snapshot: []string{"internal/gen", "infra/tables_gen.go"},
		FailHint: "The tree does not build without the samples: code outside them still uses them (the output names it). " +
			"Remove or rewrite that code first, then run gen remove-samples again.",
	}
	for _, f := range order {
		out := content[f]
		var err error
		switch goFormat[f] {
		case "imports":
			out, err = gofile.Format(f, out)
		case "gofmt":
			out, err = gofile.Gofmt(f, out)
		}
		if err != nil {
			return nil, err
		}
		p.Modifies = append(p.Modifies, plan.Modify{Path: f, Content: out, Changes: changes(f)})
	}
	p.Deletes = append(p.Deletes, Files...)
	for _, t := range TemplateOnly {
		files, err := filesUnder(root, t.Path)
		if err != nil {
			return nil, err
		}
		p.Deletes = append(p.Deletes, files...)
	}
	for _, c := range Created {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c))); errors.Is(err, fs.ErrNotExist) {
			p.Creates = append(p.Creates, plan.Create{Path: c})
		}
	}
	return p, nil
}

// refusal is the error for a tree that is not the template's.
func refusal(missing, modified, problems []string) error {
	var b strings.Builder
	b.WriteString("gen remove-samples: nothing was removed: the samples are not as the template ships them, so removing them could delete someone's work or leave half a sample behind.\n")
	if len(modified) > 0 {
		b.WriteString("\nmodified since the template (remove-samples never deletes changed files):\n")
		for _, f := range modified {
			b.WriteString("  " + f + "\n")
		}
	}
	if len(missing) > 0 {
		b.WriteString("\nmissing (already deleted by hand?):\n")
		for _, f := range missing {
			b.WriteString("  " + f + "\n")
		}
	}
	if len(problems) > 0 {
		b.WriteString("\nwiring or text that is no longer as the template has it:\n")
		for _, p := range problems {
			b.WriteString("  " + p + "\n")
		}
	}
	b.WriteString("\nEither restore those files from the template (git checkout -- <file>, or copy them) and run it again, " +
		"or finish the removal by hand: tools/gen/internal/samples/manifest.go lists everything that belongs to the samples.")
	return errors.New(b.String())
}

// changes describes the edits of file for --dry-run.
func changes(file string) []string {
	var out []string
	for _, e := range Lines {
		if e.File == file {
			out = append(out, "remove line: "+e.Line)
		}
	}
	for _, e := range Texts {
		if e.File == file {
			if e.New == "" || e.New == "\n" {
				out = append(out, "remove text: "+firstLine(e.Old)+" ...")
			} else {
				out = append(out, fmt.Sprintf("replace %q with %q", firstLine(e.Old), firstLine(e.New)))
			}
		}
	}
	if file == "api/openapi.yaml" {
		out = append(out, "remove paths: "+strings.Join(OpenAPIPaths, " "), "remove schemas: "+strings.Join(OpenAPISchemas, " "))
	}
	if slices.Contains(Docs, file) {
		out = append(out, "remove the <!-- sample --> blocks")
	}
	if goFormat[file] == "imports" {
		out = append(out, "drop the imports only the removed lines used")
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimLeft(s, "\n")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Hash is the checksum samples.sum records: SHA-256 of the content with
// CRLF line endings normalized to LF (a Windows checkout is not a change).
func Hash(b []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// parseSum reads samples.sum: "<sha256>  <path>" per line.
func parseSum(s string) (map[string]string, error) {
	out := map[string]string{}
	for i, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l == "" {
			continue
		}
		h, p, ok := strings.Cut(l, "  ")
		if !ok || len(h) != 64 {
			return nil, fmt.Errorf("%s:%d: want \"<sha256>  <path>\", got %q", SumFile, i+1, l)
		}
		out[p] = h
	}
	return out, nil
}

// FormatSum renders samples.sum for the files under root.
func FormatSum(root string) ([]byte, error) {
	var b bytes.Buffer
	files := slices.Sorted(slices.Values(Files))
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s  %s\n", Hash(src), f)
	}
	return b.Bytes(), nil
}

// Rewritten is what `gen rename-module` must also change so that the
// samples stay as the template ships them after their content changed
// (the module path in their imports): the new samples.sum and the copies
// in ExamplesDir. before and after hold the full content of the files
// that change, keyed by slash path; read reads any other file under root.
//
// A sample file's checksum is recomputed only if it matches samples.sum
// before the change: a sample that was already modified stays modified,
// so remove-samples still refuses to delete it. Likewise a copy is
// rewritten only if it was the copy of its sample before. The result holds
// only the files whose content differs from after (or from the disk).
func Rewritten(sum []byte, before, after map[string][]byte, read func(string) ([]byte, error)) (map[string][]byte, error) {
	out := map[string][]byte{}
	if _, err := parseSum(string(sum)); err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(sum), "\n")
	changed := false
	for i, l := range lines {
		h, p, ok := strings.Cut(strings.TrimRight(l, "\n"), "  ")
		if !ok {
			continue
		}
		old, isChanged := before[p]
		if !isChanged || Hash(old) != h {
			continue
		}
		lines[i] = Hash(after[p]) + "  " + p + l[len(strings.TrimRight(l, "\n")):]
		changed = true
	}
	if changed {
		out[SumFile] = []byte(strings.Join(lines, ""))
	}
	for _, f := range Examples {
		oldSrc, isChanged := before[f]
		if !isChanged {
			continue
		}
		cp := ExamplePath(f)
		have, ok := after[cp] // the copy is rewritten too (it has the same imports)
		if !ok {
			b, err := read(cp)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			have = b
		}
		prev := before[cp]
		if prev == nil {
			prev = have
		}
		if !bytes.Equal(prev, ExampleContent(f, oldSrc)) {
			continue // not the copy of its sample before either
		}
		if want := ExampleContent(f, after[f]); !bytes.Equal(have, want) {
			out[cp] = want
		}
	}
	return out, nil
}

// dropLine removes the lines of src that equal line, ignoring whitespace,
// and returns how many there were.
func dropLine(src []byte, line string) ([]byte, int) {
	want := strings.Join(strings.Fields(line), " ")
	lines := strings.SplitAfter(string(src), "\n")
	var keep []string
	n := 0
	for _, l := range lines {
		if strings.Join(strings.Fields(l), " ") == want {
			n++
			continue
		}
		keep = append(keep, l)
	}
	return []byte(strings.Join(keep, "")), n
}

// dropOpenAPI removes OpenAPIPaths and OpenAPISchemas, and returns how
// many were found and which were not.
func dropOpenAPI(src []byte) (out []byte, found int, notFound []string, err error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, 0, nil, err
	}
	root := &doc
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	drop := func(m *yaml.Node, what string, keys []string) {
		for _, k := range keys {
			i := -1
			if m != nil && m.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(m.Content); j += 2 {
					if m.Content[j].Value == k {
						i = j
						break
					}
				}
			}
			if i < 0 {
				notFound = append(notFound, what+" "+k)
				continue
			}
			m.Content = slices.Delete(m.Content, i, i+2)
			found++
		}
	}
	drop(mapValue(root, "paths"), "path", OpenAPIPaths)
	drop(mapValue(mapValue(root, "components"), "schemas"), "schema", OpenAPISchemas)
	if found == 0 {
		return src, 0, notFound, nil
	}
	out, err = yamlfmt.Encode(&doc)
	return out, found, notFound, err
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// The markers of a sample block in Markdown (each alone on its line).
const (
	BlockStart = "<!-- sample -->"
	BlockEnd   = "<!-- /sample -->"
)

// DropBlocks removes every sample block (marker lines included) from src
// and returns how many there were. A blank line on both sides of a block
// collapses into one. Markers must pair up and must not nest.
func DropBlocks(src []byte) ([]byte, int, error) {
	lines := strings.SplitAfter(string(src), "\n")
	var out []string
	n, start := 0, -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case t == BlockStart && start >= 0:
			return nil, 0, fmt.Errorf("line %d: %s inside the block opened on line %d", i+1, BlockStart, start+1)
		case t == BlockStart:
			start = i
		case t == BlockEnd && start < 0:
			return nil, 0, fmt.Errorf("line %d: %s without %s", i+1, BlockEnd, BlockStart)
		case t == BlockEnd:
			n++
			start = -1
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "" {
				out = out[:len(out)-1]
			}
		case start >= 0:
		default:
			out = append(out, l)
		}
	}
	if start >= 0 {
		return nil, 0, fmt.Errorf("line %d: %s is never closed", start+1, BlockStart)
	}
	return []byte(strings.Join(out, "")), n, nil
}

// filesUnder lists the files at p (a file or a directory) under root, as
// slash paths; nothing if p does not exist.
func filesUnder(root, p string) ([]string, error) {
	full := filepath.Join(root, filepath.FromSlash(p))
	st, err := os.Stat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case !st.IsDir():
		return []string{p}, nil
	}
	var out []string
	err = filepath.WalkDir(full, func(fp string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, fp)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	slices.Sort(out)
	return out, err
}

// Present reports whether the tree under root still has any sample file.
// Tooling that only makes sense with the samples (make test-remove-samples,
// testgen's sample jobs and crons) asks it.
func Present(root string) bool {
	for _, f := range Files {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f))); err == nil {
			return true
		}
	}
	return false
}
