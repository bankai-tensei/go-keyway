package dynamogen

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// Result lists what Generate changed, as slash paths relative to root.
type Result struct {
	Written []string // created or changed
	Removed []string // stale generated files deleted
}

// LoadAll parses every root/db/dynamo/*.yaml, sorted by file name. Any
// invalid file fails the whole run (nothing is written).
func LoadAll(root string) ([]*Table, error) {
	matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(SpecDir), "*.yaml"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	var tables []*Table
	var errs []error
	for _, m := range matches {
		src, err := os.ReadFile(m)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, m)
		if err != nil {
			rel = m
		}
		t, err := Parse(filepath.ToSlash(rel), src)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		tables = append(tables, t)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return tables, nil
}

// Generate regenerates every output from root/db/dynamo/*.yaml. It owns
// internal/gen/dynamo entirely (files there that it did not produce are
// deleted, e.g. after a declaration was removed) and infra/tables_gen.go.
// Unchanged files are not rewritten. Zero declarations is valid: the
// outputs then define no tables.
func Generate(root string) (Result, error) {
	var res Result
	tables, err := LoadAll(root)
	if err != nil {
		return res, err
	}
	files, err := Render(tables)
	if err != nil {
		return res, err
	}

	genDir := filepath.Join(root, filepath.FromSlash(GenDir))
	if err := os.MkdirAll(genDir, 0o755); err != nil {
		return res, err
	}
	entries, err := os.ReadDir(genDir)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		rel := path.Join(GenDir, e.Name())
		if _, keep := files[rel]; keep {
			continue
		}
		if e.IsDir() {
			return res, fmt.Errorf("%s: unexpected directory in generated package %s", rel, GenDir)
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			return res, err
		}
		res.Removed = append(res.Removed, rel)
	}

	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, rel := range paths {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if old, err := os.ReadFile(full); err == nil && bytes.Equal(old, files[rel]) {
			continue
		}
		if err := os.WriteFile(full, files[rel], 0o644); err != nil {
			return res, err
		}
		res.Written = append(res.Written, rel)
	}
	return res, nil
}
