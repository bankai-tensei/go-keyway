package resource

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// extensionGlobs are where hand-written extensions of a resource go
// (docs/agents/extending.md 「リソースの手書きの拡張」): files named <name>_<topic>
// next to the resource's own files, where <name> is the singular (or the
// plural). %s is the name.
var extensionGlobs = []string{
	"internal/domain/%s_*.go",
	"internal/service/%s_*.go",
	"internal/service/servicetest/%s_*.go",
	"internal/repository/pg/%s_*.go",
	"internal/repository/dynamo/%s_*.go",
	"internal/repository/contracttest/%s_*.go",
	"internal/app/%s_*_test.go",
	"db/queries/%s_*.sql",
}

// Extensions returns the hand-written extension files of r under root:
// files matching extensionGlobs for r's singular or plural, and migrations
// NNNNNN_<verb>_<singular|plural>[_<topic>] other than r's own
// create_<plural>. others are the singular and plural names of the other
// resources: a file whose name starts with a longer one of them belongs to
// that resource (note_tag_x.go belongs to note_tags, not to notes). r's
// generated files are never extensions. Jobs and crons are not files of
// this rule; they belong to the resource whose service their handler takes
// (jobcron.Owned).
func Extensions(root string, r *Resource, others []string) ([]string, error) {
	own := map[string]bool{}
	for _, f := range r.Files() {
		own[f] = true
	}
	mine := func(rest string) bool {
		match := ""
		for _, n := range []string{r.Singular, r.Plural} {
			if (rest == n || strings.HasPrefix(rest, n+"_")) && len(n) > len(match) {
				match = n
			}
		}
		if match == "" {
			return false
		}
		for _, o := range others {
			if len(o) > len(match) && (rest == o || strings.HasPrefix(rest, o+"_")) {
				return false
			}
		}
		return true
	}
	seen := map[string]bool{}
	var out []string
	for _, g := range extensionGlobs {
		for _, n := range []string{r.Singular, r.Plural} {
			matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(fmt.Sprintf(g, n))))
			if err != nil {
				return nil, err
			}
			for _, m := range matches {
				rel, err := filepath.Rel(root, m)
				if err != nil {
					return nil, err
				}
				rel = filepath.ToSlash(rel)
				base := strings.TrimSuffix(strings.TrimSuffix(path.Base(rel), path.Ext(rel)), "_test")
				if own[rel] || seen[rel] || !mine(base) {
					continue
				}
				seen[rel] = true
				out = append(out, rel)
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(MigrationsDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		m := migrationRE.FindStringSubmatch(e.Name())
		if m == nil || m[2] == r.MigrationName() {
			continue
		}
		if _, rest, ok := strings.Cut(m[2], "_"); ok && mine(rest) {
			out = append(out, MigrationsDir+"/"+e.Name())
		}
	}
	slices.Sort(out)
	return out, nil
}
