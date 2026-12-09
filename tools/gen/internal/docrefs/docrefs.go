// Package docrefs checks that references to the agent documentation
// resolve: AGENTS.md and docs/agents/*.md, and the headings in them.
//
// The documents are split by task (AGENTS.md is the entry point, the
// details live in docs/agents/<topic>.md), and code, generator and lint
// messages, templates and the documents themselves point into them. A
// reference names a file and, optionally, a heading, never a section
// number (numbers shift whenever a section is added):
//
//   - in Markdown, a relative link: [text](docs/agents/gen.md#命名規約),
//     whose anchor is the GitHub slug of the heading (Slug);
//   - anywhere else (Go comments and messages, YAML, Makefile, ...), the
//     path followed by the heading in corner brackets:
//     docs/agents/extending.md 「生成した操作を外す」. The heading is
//     compared as written, without backquotes.
//
// Check runs in `make test` (docrefs_test.go), in the template and after
// `gen remove-samples`, so a heading that only exists inside a
// <!-- sample --> block cannot be referenced from outside one.
package docrefs

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Problem is a reference that does not resolve.
type Problem struct {
	File string // slash-separated, relative to the root
	Line int
	Msg  string
}

func (p Problem) String() string { return fmt.Sprintf("%s:%d: %s", p.File, p.Line, p.Msg) }

// IsDoc reports whether f is one of the agent documents.
func IsDoc(f string) bool {
	return f == "AGENTS.md" || (strings.HasPrefix(f, "docs/agents/") && strings.HasSuffix(f, ".md"))
}

// scanned reports whether f may hold references: text files of the
// repository, except generated code and dependencies.
func scanned(f string) bool {
	if strings.HasPrefix(f, "internal/gen/") || strings.Contains(f, "node_modules/") || strings.HasPrefix(f, ".git/") {
		return false
	}
	switch path.Base(f) {
	case "Makefile", ".env.example":
		return true
	}
	switch path.Ext(f) {
	case ".md", ".go", ".tmpl", ".yaml", ".yml", ".txt", ".sql", ".diff":
		return true
	}
	return false
}

var (
	// textRef: a document path, then optionally headings in 「」.
	textRef  = regexp.MustCompile(`((?:docs/agents/[a-z0-9-]+|AGENTS)\.md)((?:\s?「[^」]+」)*)`)
	heading  = regexp.MustCompile(`「([^」]+)」`)
	mdLink   = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	mdHead   = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	sectionN = regexp.MustCompile(`\x{00a7}\s?[0-9]`) // the section sign
)

// Slug approximates GitHub's anchor for a heading (github-slugger): lower
// case, every character that is not a letter, digit, mark, '-' or '_'
// dropped (punctuation and symbols, full-width ones too), each space
// turned into '-'. Inline code is rendered as its text.
func Slug(h string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(h) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Headings returns the headings of a Markdown document as written (without
// backquotes), skipping fenced code blocks, and the problems with them:
// two headings with the same text could not be told apart by a reference.
func Headings(name string, src []byte) ([]string, []Problem) {
	var (
		out      []string
		problems []Problem
		seen     = map[string]int{}
	)
	forEachLine(src, func(n int, line string) {
		m := mdHead.FindStringSubmatch(line)
		if m == nil {
			return
		}
		h := strings.ReplaceAll(m[2], "`", "")
		if first, dup := seen[h]; dup {
			problems = append(problems, Problem{name, n, fmt.Sprintf("heading %q repeats the one on line %d; headings must be unique so references can name them", h, first)})
			return
		}
		seen[h] = n
		out = append(out, h)
	})
	return out, problems
}

// forEachLine calls fn for every line outside fenced code blocks.
func forEachLine(src []byte, fn func(n int, line string)) {
	fence := ""
	for i, line := range strings.Split(string(src), "\n") {
		t := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		fn(i+1, line)
	}
}

// Check reads files (slash-separated, relative to root) and returns every
// reference to the agent documents that does not resolve, every section
// number (§), and every Markdown link to a missing file or heading.
func Check(root string, files []string) ([]Problem, error) {
	read := func(f string) ([]byte, error) { return os.ReadFile(filepath.Join(root, filepath.FromSlash(f))) }
	exists := func(f string) bool {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(f)))
		return err == nil
	}
	var problems []Problem
	docs := map[string]map[string]bool{} // doc → heading text and slug → true
	slugs := map[string]map[string]bool{}
	for _, f := range files {
		if !IsDoc(f) {
			continue
		}
		src, err := read(f)
		if err != nil {
			return nil, err
		}
		hs, ps := Headings(f, src)
		problems = append(problems, ps...)
		docs[f], slugs[f] = map[string]bool{}, map[string]bool{}
		for _, h := range hs {
			docs[f][h] = true
			slugs[f][Slug(h)] = true
		}
	}
	for _, f := range files {
		if !scanned(f) {
			continue
		}
		src, err := read(f)
		if err != nil {
			return nil, err
		}
		isMD := path.Ext(f) == ".md"
		check := func(n int, line string) {
			if sectionN.MatchString(line) {
				problems = append(problems, Problem{f, n, "refers to a section by number (§); name the document and its heading instead (AGENTS.md 「文書への参照の書き方」)"})
			}
			for _, m := range textRef.FindAllStringSubmatch(line, -1) {
				doc := m[1]
				hs, ok := docs[doc]
				if !ok {
					problems = append(problems, Problem{f, n, doc + " does not exist"})
					continue
				}
				for _, h := range heading.FindAllStringSubmatch(m[2], -1) {
					if !hs[h[1]] {
						problems = append(problems, Problem{f, n, fmt.Sprintf("%s has no heading %q", doc, h[1])})
					}
				}
			}
			if !isMD {
				return
			}
			for _, m := range mdLink.FindAllStringSubmatch(line, -1) {
				target := m[1]
				if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				file, anchor, _ := strings.Cut(target, "#")
				if file == "" {
					file = f
				} else {
					file = path.Clean(path.Join(path.Dir(f), file))
				}
				if !exists(file) {
					problems = append(problems, Problem{f, n, fmt.Sprintf("link to %s: %s does not exist", target, file)})
					continue
				}
				if anchor == "" || path.Ext(file) != ".md" {
					continue
				}
				known, ok := slugs[file]
				if !ok {
					s, err := read(file)
					if err != nil {
						return
					}
					hs, _ := Headings(file, s)
					known = map[string]bool{}
					for _, h := range hs {
						known[Slug(h)] = true
					}
					slugs[file] = known
				}
				if !known[anchor] {
					problems = append(problems, Problem{f, n, fmt.Sprintf("link to %s: %s has no heading with the anchor #%s", target, file, anchor)})
				}
			}
		}
		if isMD {
			forEachLine(src, check)
		} else {
			for i, line := range strings.Split(string(src), "\n") {
				check(i+1, line)
			}
		}
	}
	return problems, nil
}
