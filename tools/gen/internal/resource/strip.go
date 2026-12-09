package resource

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

// Strip removes a resource from the tree under root: its files, its
// migrations, its OpenAPI paths and schemas, and every line in the marker
// files that mentions its wiring identifiers. It is the inverse of
// `gen resource` for tools/gen/roundtrip, which strips a hand-written
// resource, regenerates it and diffs. Generated outputs (internal/gen,
// infra/tables_gen.go) are left to `make generate`.
//
// Strip works from names, not from the generator's output, so lines and
// files that the generator would spell differently are left behind and
// show up in the round-trip diff.
func Strip(root string, r *Resource) error {
	var errs []error
	for _, f := range r.Files() {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(f))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(MigrationsDir)))
	for _, e := range entries {
		if m := migrationRE.FindStringSubmatch(e.Name()); m != nil && m[2] == r.MigrationName() {
			errs = append(errs, os.Remove(filepath.Join(root, filepath.FromSlash(MigrationsDir), e.Name())))
		}
	}
	errs = append(errs, stripOpenAPI(root, r))

	ids := []string{r.Go + "Handler", "New" + r.Go + "Handler", r.Go + "Service", r.Lower + "Repo", r.Lower + "Service"}
	re := regexp.MustCompile(`\b(` + strings.Join(ids, "|") + `)\b`)
	for _, file := range []string{ServerPath, AppPath} {
		path := filepath.Join(root, filepath.FromSlash(file))
		src, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var keep []string
		for l := range strings.SplitSeq(string(src), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "//") || !re.MatchString(l) {
				keep = append(keep, l)
			}
		}
		out, err := gofile.Format(file, []byte(strings.Join(keep, "\n")))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, os.WriteFile(path, out, 0o644))
	}
	return errors.Join(errs...)
}

func stripOpenAPI(root string, r *Resource) error {
	path := filepath.Join(root, filepath.FromSlash(SpecPath))
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return err
	}
	rt := docRoot(&doc)
	drop := func(m *yaml.Node, keys ...string) {
		if m == nil {
			return
		}
		var out []*yaml.Node
		for i := 0; i+1 < len(m.Content); i += 2 {
			k := m.Content[i].Value
			if !slices.Contains(keys, k) {
				out = append(out, m.Content[i], m.Content[i+1])
			}
		}
		m.Content = out
	}
	drop(mapValue(rt, "paths"), "/"+r.Plural, "/"+r.Plural+"/{id}")
	drop(mapValue(mapValue(rt, "components"), "schemas"), r.Go, r.Go+"Input", r.Go+"List")
	out, err := yamlfmt.Encode(&doc)
	if err != nil {
		return fmt.Errorf("%s: %w", SpecPath, err)
	}
	return os.WriteFile(path, out, 0o644)
}
