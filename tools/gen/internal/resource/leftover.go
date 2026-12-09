package resource

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TODOMarker is the scaffold TODO gen resource writes above
// initial<R>State when the resource has read-only fields.
const TODOMarker = "TODO(gen resource)"

// Leftovers returns one problem per TODO(gen resource) under internal/
// (`go run ./tools/gen check`, part of make lint).
//
// gen resource writes the TODO above initial<R>State, whose zero values
// are placeholders for the initial values of the server-managed
// (name:type:readonly) fields. Unlike the job and cron stubs, nothing in
// the code shows whether the developer decided (zero may be the right
// value), so the TODO itself is the signal: make lint fails while it is
// there, and deleting it records the decision. Only internal/ is scanned
// (the templates in tools/gen contain the marker on purpose).
func Leftovers(root string) ([]string, error) {
	var problems []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for n := 1; sc.Scan(); n++ {
			if strings.Contains(sc.Text(), TODOMarker) {
				problems = append(problems, fmt.Sprintf("%s:%d: %s left over: %s", rel, n, TODOMarker, leftoverHint(rel)))
			}
		}
		return sc.Err()
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(problems)
	return problems, nil
}

func leftoverHint(rel string) string {
	if strings.HasPrefix(rel, "internal/service/") && !strings.HasSuffix(rel, "_test.go") {
		return "the generated initial values of the server-managed (read-only) fields are zero-value placeholders. " +
			"Set each one in initial<R>State to the value a new item starts with (zero is fine if you mean it), " +
			"make want<R> in the service test match, then delete the TODO (docs/agents/gen.md 「サーバーが設定するフィールド」)"
	}
	return "do what the TODO says, then delete it (docs/agents/gen.md 「サーバーが設定するフィールド」)"
}
