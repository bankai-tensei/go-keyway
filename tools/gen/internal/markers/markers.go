// Package markers is the registry of generator insertion points.
//
// A marker is a line comment `// gen:insert:<name>` in a hand-written Go
// file. Generators append code immediately above the marker (keeping the
// marker last), so repeated runs keep inserting in order. Check verifies
// that every registered marker exists exactly once, in its registered file,
// and that no unregistered marker exists anywhere in the repository
// (root module and infra/).
package markers

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Prefix starts every marker comment.
const Prefix = "// gen:insert:"

// Marker is one insertion point.
type Marker struct {
	// Name is the part after "gen:insert:".
	Name string
	// File is the slash-separated path relative to the repository root.
	File string
	// Purpose says what the generator inserts there.
	Purpose string
}

// Comment returns the exact comment text.
func (m Marker) Comment() string { return Prefix + m.Name }

// All is the registry. Adding a marker to the source without adding it
// here (or vice versa) fails `go run ./tools/gen check`.
var All = []Marker{
	{Name: "handler-fields", File: "internal/handler/server.go", Purpose: "embedded <Resource>Handler fields of handler.Server"},
	{Name: "handler-deps", File: "internal/handler/server.go", Purpose: "service fields of handler.Deps"},
	{Name: "handler-init", File: "internal/handler/server.go", Purpose: "<Resource>Handler construction in handler.NewServer"},
	{Name: "app-repositories", File: "internal/app/api.go", Purpose: "repository construction in app.NewAPI"},
	{Name: "app-services", File: "internal/app/api.go", Purpose: "service construction in app.NewAPI"},
	{Name: "app-handler-deps", File: "internal/app/api.go", Purpose: "handler.Deps field values in app.NewAPI"},
	{Name: "app-jobs", File: "internal/app/jobs.go", Purpose: "job.Register line per job in app.registerJobs"},
	{Name: "app-crons", File: "internal/app/cron.go", Purpose: "r.Register line per cron in app.registerCrons"},
	{Name: "infra-jobs", File: "infra/stack.go", Purpose: "k.addJob line per job (SQS queue + DLQ + worker event source) in addQueues"},
	{Name: "infra-crons", File: "infra/stack.go", Purpose: "k.addCron line per cron (EventBridge Scheduler schedule) in addSchedules"},
}

// markerRE matches a marker on a line of its own (code and string literals
// that merely mention the prefix are ignored).
var markerRE = regexp.MustCompile(`^\s*//\s*gen:insert:([A-Za-z0-9_-]*)\s*$`)

// skipDirs are not scanned: dependencies, build output, test fixtures.
// infra/ IS scanned (it holds markers too), but not its node_modules or cdk.out.
var skipDirs = map[string]bool{"node_modules": true, "cdk.out": true, "dist": true, "testdata": true}

// Check scans root and returns one message per problem (nil if none).
func Check(root string) ([]string, error) {
	type hit struct {
		file string
		line int
	}
	found := map[string][]hit{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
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
			for _, m := range markerRE.FindAllStringSubmatch(sc.Text(), -1) {
				found[m[1]] = append(found[m[1]], hit{rel, n})
			}
		}
		return sc.Err()
	})
	if err != nil {
		return nil, err
	}

	var problems []string
	known := map[string]bool{}
	for _, m := range All {
		known[m.Name] = true
		hits := found[m.Name]
		switch {
		case len(hits) == 0:
			problems = append(problems, fmt.Sprintf("marker %q missing: expected exactly once in %s", m.Comment(), m.File))
		case len(hits) > 1:
			locs := make([]string, 0, len(hits))
			for _, h := range hits {
				locs = append(locs, fmt.Sprintf("%s:%d", h.file, h.line))
			}
			problems = append(problems, fmt.Sprintf("marker %q appears %d times (%s): expected exactly once in %s", m.Comment(), len(hits), strings.Join(locs, ", "), m.File))
		case hits[0].file != m.File:
			problems = append(problems, fmt.Sprintf("marker %q is in %s:%d, expected in %s", m.Comment(), hits[0].file, hits[0].line, m.File))
		}
	}
	for name, hits := range found {
		if !known[name] {
			for _, h := range hits {
				problems = append(problems, fmt.Sprintf("%s:%d: unknown marker %q (register it in tools/gen/internal/markers)", h.file, h.line, Prefix+name))
			}
		}
	}
	slices.Sort(problems)
	return problems, nil
}
