// Package plan is the validate-then-write machinery shared by the
// generators (`gen resource`, `gen job`, `gen cron`) and `gen
// remove-samples`.
//
// A generator computes a Plan in memory: files to create (with their full
// content), files to modify (with their full new content) and files to
// delete. Nothing is
// written while the plan is built, so every check (target files absent,
// markers present once, names free) happens first. Apply then writes the
// whole plan, runs the follow-up steps (make generate, go build), and on
// any failure restores every file it touched, so a failed run leaves the
// tree as it was.
package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
)

// Create is a file the plan adds. It must not exist.
type Create struct {
	Path    string // slash path relative to the root
	Content []byte
}

// Modify is an existing file the plan rewrites.
type Modify struct {
	Path    string
	Content []byte
	// Changes describe the edit for --dry-run, one line each.
	Changes []string
}

// Plan is everything one generator run writes.
type Plan struct {
	Title    string // e.g. "resource widgets (store pg)"
	Creates  []Create
	Modifies []Modify
	// Deletes lists slash paths of existing files the plan removes.
	// Directories left empty by a delete are removed too (and recreated on
	// rollback).
	Deletes []string
	// Then lists the follow-up commands (run from the root, in order).
	Then [][]string
	// Snapshot lists slash paths (files or directories) that the follow-up
	// commands may rewrite; they are restored if a command fails.
	Snapshot []string
	// FailHint ends the error when a follow-up command fails (what the user
	// should do). Empty: the generators' hint (the generated code does not
	// build).
	FailHint string
	// PreCheck lists the follow-up commands (elements of Then, compared by
	// their arguments) that also run on the unmodified tree before anything
	// is written, so a failure afterwards can be told apart from a tree
	// that was already broken. See Apply.
	PreCheck [][]string
}

// CheckAbsent returns one error per Create whose path already exists.
func (p *Plan) CheckAbsent(root string) error {
	var errs []error
	for _, c := range p.Creates {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(c.Path))); err == nil {
			errs = append(errs, fmt.Errorf("%s already exists; gen never overwrites files (there is no --force). Remove it, or choose another name", c.Path))
		} else if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Print writes the plan as --dry-run shows it.
func (p *Plan) Print(w io.Writer) {
	_, _ = fmt.Fprintf(w, "gen %s\n", p.Title)
	for _, c := range p.Creates {
		_, _ = fmt.Fprintf(w, "  create  %s\n", c.Path)
	}
	for _, m := range p.Modifies {
		_, _ = fmt.Fprintf(w, "  modify  %s\n", m.Path)
		for _, ch := range m.Changes {
			_, _ = fmt.Fprintf(w, "            %s\n", ch)
		}
	}
	for _, d := range p.Deletes {
		_, _ = fmt.Fprintf(w, "  delete  %s\n", d)
	}
	for _, cmd := range p.Then {
		_, _ = fmt.Fprintf(w, "  run     %s\n", strings.Join(cmd, " "))
	}
}

// Options control Apply.
type Options struct {
	// RunThen runs the follow-up commands. Tests that only inspect the
	// written files turn it off.
	RunThen bool
	// Stdout and Stderr receive the follow-up commands' output.
	Stdout, Stderr io.Writer
}

// saved is the state of one path before Apply touched it.
type saved struct {
	path    string // OS path
	content []byte // nil: did not exist
	mode    fs.FileMode
}

// Apply writes the plan under root and runs the follow-up commands. On any
// failure it restores every file it wrote and every snapshot path, and
// returns the error; nothing of the plan remains (except in the last case
// below).
//
// The PreCheck commands run first, on the unmodified tree, so that a
// failing follow-up command can be judged:
//   - it passed before: the written files broke the tree (a clash or a
//     generator bug); everything is rolled back.
//   - it failed before and passes now: the tree was broken because the
//     generated code did not exist yet (e.g. a service already enqueued
//     domain.<Name>Job); that is success, and a note says so.
//   - it failed before and still fails, and the output names a written
//     file: the tree must be fixed first; everything is rolled back.
//   - it failed before and still fails, but not in the written files: the
//     remaining errors are the user's (e.g. fields of a payload the
//     generator creates empty). The files are kept, so the user fixes only
//     those errors, and the error wraps ErrKeptBroken.
func (p *Plan) Apply(ctx context.Context, root string, opt Options) (err error) {
	if err := p.CheckAbsent(root); err != nil {
		return err
	}
	var undo []saved
	restore := func() {
		for _, s := range slices.Backward(undo) {
			if s.content == nil {
				_ = os.Remove(s.path)
				continue
			}
			_ = os.MkdirAll(filepath.Dir(s.path), 0o755) // a delete may have removed it
			_ = os.WriteFile(s.path, s.content, s.mode)
		}
	}
	var pre map[string]result
	if opt.RunThen {
		pre = p.preCheck(ctx, root)
	}
	snap, err := snapshot(root, p.Snapshot)
	if err != nil {
		return err
	}
	kept := false
	defer func() {
		if err != nil && !kept {
			restore()
			if rerr := snap.restore(); rerr != nil {
				err = errors.Join(err, fmt.Errorf("restoring generated files: %w", rerr))
			}
			err = fmt.Errorf("%w\n\ngen: every change was rolled back; the tree is as it was", err)
		}
	}()

	for _, c := range p.Creates {
		path := filepath.Join(root, filepath.FromSlash(c.Path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		undo = append(undo, saved{path: path})
		if _, err := f.Write(c.Content); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	for _, m := range p.Modifies {
		path := filepath.Join(root, filepath.FromSlash(m.Path))
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		undo = append(undo, saved{path: path, content: old, mode: st.Mode().Perm()})
		if err := os.WriteFile(path, m.Content, st.Mode().Perm()); err != nil {
			return err
		}
	}
	for _, d := range p.Deletes {
		path := filepath.Join(root, filepath.FromSlash(d))
		st, err := os.Stat(path)
		if err != nil {
			return err
		}
		if st.IsDir() {
			return fmt.Errorf("%s is a directory; a plan deletes files", d)
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		undo = append(undo, saved{path: path, content: old, mode: st.Mode().Perm()})
		if err := os.Remove(path); err != nil {
			return err
		}
		removeEmptyParents(root, filepath.Dir(path))
	}
	if !opt.RunThen {
		return nil
	}
	for _, args := range p.Then {
		out, err := run(ctx, root, args, opt)
		if err == nil {
			continue
		}
		cmdline := strings.Join(args, " ")
		shown := out // repeated in the error only when nobody saw it
		if opt.Stdout != nil && opt.Stderr != nil {
			shown = "(output above)\n"
		}
		before, checked := pre[cmdline]
		if !checked || before.err == nil {
			hint := p.FailHint
			if hint == "" {
				hint = "The generated code does not build. If the output names a clash with existing code, choose another name; otherwise report it as a generator bug"
				if checked {
					hint += " (`" + cmdline + "` passed on the tree before the files were written)"
				}
			}
			return fmt.Errorf("`%s` failed after writing the files: %w\n%s%s", cmdline, err, shown, hint)
		}
		// The command failed before anything was written too: the tree was
		// already broken. Keep the files unless the errors point into them.
		written := p.writtenIn(out, args)
		if len(written) > 0 {
			return fmt.Errorf("`%s` failed before the files were written (the tree was already broken):\n%s\n"+
				"and it still fails after writing them, now also in the generated files (%s):\n%s"+
				"Fix the tree first (make it build: go build ./... && go vet -tags contract ./internal/...), then run gen again",
				cmdline, before.out, strings.Join(written, ", "), shown)
		}
		kept = true
		return fmt.Errorf("%w: `%s` failed before the files were written, and it still fails after writing them, "+
			"but not in the generated files: the remaining errors are in code that was already broken "+
			"(typically code written before this generator ran, e.g. a service that enqueues domain.<Name>Job{...} with fields the new empty payload does not have yet).\n\n"+
			"Before:\n%s\nAfter (fix these):\n%s\n"+
			"The generated files are KEPT (nothing was rolled back):\n%s\n"+
			"Fix the remaining errors (e.g. add the fields to the payload type), then run the remaining checks: %s",
			ErrKeptBroken, cmdline, before.out, shown, p.fileList(), p.remaining(args))
	}
	if broken := slices.ContainsFunc(slices.Collect(maps.Values(pre)), func(r result) bool { return r.err != nil }); broken && opt.Stdout != nil {
		_, _ = fmt.Fprintln(opt.Stdout, "gen: the tree did not build before generation; it builds now (the generated code supplied what was missing)")
	}
	return nil
}

// ErrKeptBroken is returned (wrapped) by Apply when the tree was already
// broken before the plan was written and still is afterwards, but not in
// the written files: the files are kept, and the error lists what to fix.
var ErrKeptBroken = errors.New("the tree was already broken before generation; it still does not build")

// result is the outcome of one command.
type result struct {
	out string
	err error
}

// run runs one follow-up command from root. The output goes to opt's
// writers when both are set; it is always returned too, for the error.
func run(ctx context.Context, root string, args []string, opt Options) (string, error) {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = root
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if opt.Stdout != nil && opt.Stderr != nil {
		cmd.Stdout, cmd.Stderr = io.MultiWriter(&out, opt.Stdout), io.MultiWriter(&out, opt.Stderr)
	}
	err := cmd.Run()
	return out.String(), err
}

// preCheck runs the PreCheck commands on the unmodified tree. The output
// is not shown (it is part of the error if it matters).
func (p *Plan) preCheck(ctx context.Context, root string) map[string]result {
	res := map[string]result{}
	for _, args := range p.PreCheck {
		out, err := run(ctx, root, args, Options{})
		res[strings.Join(args, " ")] = result{out, err}
	}
	return res
}

// writtenIn returns the plan's files that out (the output of args) names.
// A command run with `go -C <dir>` names files relative to dir.
func (p *Plan) writtenIn(out string, args []string) []string {
	dir := ""
	if i := slices.Index(args, "-C"); i >= 0 && i+1 < len(args) {
		dir = strings.TrimSuffix(args[i+1], "/") + "/"
	}
	var paths []string
	for _, c := range p.Creates {
		paths = append(paths, c.Path)
	}
	for _, m := range p.Modifies {
		paths = append(paths, m.Path)
	}
	var found []string
	for _, path := range paths {
		rel, ok := strings.CutPrefix(path, dir)
		if strings.Contains(out, path) || (dir != "" && ok && strings.Contains(out, rel)) {
			found = append(found, path)
		}
	}
	return found
}

// fileList lists the created and modified files, one per line.
func (p *Plan) fileList() string {
	var b strings.Builder
	for _, c := range p.Creates {
		fmt.Fprintf(&b, "  created  %s\n", c.Path)
	}
	for _, m := range p.Modifies {
		fmt.Fprintf(&b, "  modified %s\n", m.Path)
	}
	return b.String()
}

// remaining is the follow-up commands from failed on, as one line.
func (p *Plan) remaining(failed []string) string {
	i := slices.IndexFunc(p.Then, func(a []string) bool { return slices.Equal(a, failed) })
	var cmds []string
	for _, a := range p.Then[i:] {
		cmds = append(cmds, strings.Join(a, " "))
	}
	return strings.Join(cmds, " && ")
}

// removeEmptyParents removes dir and its parents up to (not including)
// root while they are empty.
func removeEmptyParents(root, dir string) {
	root = filepath.Clean(root)
	for dir = filepath.Clean(dir); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil { // fails unless empty
			return
		}
	}
}

// snap holds the content of the snapshot paths.
type snap struct {
	dirs  []string          // OS paths of snapshotted directories
	files map[string][]byte // OS path → content (for files that existed)
	abs   map[string]bool   // snapshotted file paths that did not exist
}

func snapshot(root string, paths []string) (*snap, error) {
	s := &snap{files: map[string][]byte{}, abs: map[string]bool{}}
	for _, p := range paths {
		full := filepath.Join(root, filepath.FromSlash(p))
		st, err := os.Stat(full)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			s.abs[full] = true
			continue
		case err != nil:
			return nil, err
		}
		if !st.IsDir() {
			b, err := os.ReadFile(full)
			if err != nil {
				return nil, err
			}
			s.files[full] = b
			continue
		}
		s.dirs = append(s.dirs, full)
		err = filepath.WalkDir(full, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			s.files[path] = b
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

// restore puts every snapshotted file back and deletes files that appeared
// in a snapshotted directory (or at a snapshotted path that was absent).
func (s *snap) restore() error {
	var errs []error
	for _, dir := range s.dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return fs.SkipDir // the command deleted it; restored below
			case err != nil:
				return err
			case d.IsDir():
				return nil
			}
			if _, ok := s.files[path]; !ok {
				errs = append(errs, os.Remove(path))
			}
			return nil
		})
		errs = append(errs, err)
	}
	for path := range s.abs {
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
		}
	}
	for path, b := range s.files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, os.WriteFile(path, b, 0o644))
	}
	return errors.Join(errs...)
}

// CheckDecls reports Go package-level names that a created file declares
// and its package already has (e.g. a resource or job named after an
// existing type), so a clash is caught before anything is written instead
// of by the compiler afterwards. hint ends each message (what to do).
func CheckDecls(root string, creates []Create, hint string) error {
	type pkgKey struct{ dir, name string }
	existing := map[pkgKey]map[string]string{} // name → file
	load := func(k pkgKey) (map[string]string, error) {
		if m, ok := existing[k]; ok {
			return m, nil
		}
		m := map[string]string{}
		existing[k] = m
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(k.dir), "*.go"))
		if err != nil {
			return nil, err
		}
		for _, f := range matches {
			src, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			pkg, err := gofile.PackageClause(f, src)
			if err != nil || pkg != k.name {
				continue
			}
			decls, err := gofile.TopLevelNames(f, src)
			if err != nil {
				continue // a broken file is the compiler's business
			}
			for _, d := range decls {
				m[d] = path.Join(k.dir, filepath.Base(f))
			}
		}
		return m, nil
	}
	var errs []error
	for _, c := range creates {
		if !strings.HasSuffix(c.Path, ".go") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.Path))); err == nil {
			continue // reported by CheckAbsent
		}
		pkg, err := gofile.PackageClause(c.Path, c.Content)
		if err != nil {
			return err
		}
		have, err := load(pkgKey{path.Dir(c.Path), pkg})
		if err != nil {
			return err
		}
		decls, err := gofile.TopLevelNames(c.Path, c.Content)
		if err != nil {
			return err
		}
		for _, d := range decls {
			if f, ok := have[d]; ok {
				errs = append(errs, fmt.Errorf("%s would declare %s, which %s already declares; %s", c.Path, d, f, hint))
			}
		}
	}
	slices.SortFunc(errs, func(a, b error) int { return strings.Compare(a.Error(), b.Error()) })
	return errors.Join(errs...)
}
