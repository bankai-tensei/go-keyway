package resource

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
)

func fieldNames(fs []Field) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Name
	}
	return out
}

// Options control Run.
type Options struct {
	// DryRun prints the plan and writes nothing.
	DryRun bool
	// SkipThen writes the files but does not run make generate / go build.
	// Only tools that drive the generator programmatically set it (tests,
	// tools/gen/roundtrip); the CLI always runs them.
	SkipThen bool
	Stdout   io.Writer
	Stderr   io.Writer
}

// Run validates spec, builds the plan and applies it (or prints it).
func Run(ctx context.Context, root string, spec Spec, opt Options) error {
	if spec.Store == "" {
		cfg, err := LoadConfig(root)
		if err != nil {
			return err
		}
		spec.Store = cfg.DefaultStore
	}
	r, err := New(spec)
	if err != nil {
		return fmt.Errorf("gen resource: nothing was written:\n%w", err)
	}
	p, err := Build(root, r)
	if err != nil {
		return err
	}
	if opt.DryRun {
		p.Print(opt.Stdout)
		_, _ = fmt.Fprintln(opt.Stdout, "dry run: nothing was written")
		return nil
	}
	if err := p.Apply(ctx, root, plan.Options{RunThen: !opt.SkipThen, Stdout: opt.Stdout, Stderr: opt.Stderr}); err != nil {
		return err
	}
	for _, c := range p.Creates {
		_, _ = fmt.Fprintln(opt.Stdout, "created ", c.Path)
	}
	for _, m := range p.Modifies {
		_, _ = fmt.Fprintln(opt.Stdout, "modified", m.Path)
	}
	if opt.SkipThen {
		_, _ = fmt.Fprintln(opt.Stdout, "not run: make generate, go build (run them before using the resource)")
		return nil
	}
	_, _ = fmt.Fprintf(opt.Stdout, `gen resource %s: done; the repository builds.
Next: fill in business rules in internal/service/%s.go (validation, more
queries) and make the test inputs satisfy them in their one place,
internal/service/servicetest/%s.go (%sInput); then run:
make lint && make test && make test-contract
`, r.Plural, r.Singular, r.Singular, r.Go)
	if r.HasReadOnly() {
		_, _ = fmt.Fprintf(opt.Stdout, `make lint fails until you decide the initial values of the read-only fields
(%s): they are zero-value placeholders. Set them in initial%sState
(internal/service/%s.go) and in want%s (internal/service/%s_test.go),
then delete the %s comment.
`, strings.Join(fieldNames(r.ReadOnlyFields()), ", "), r.Go, r.Singular, r.Go, r.Singular, TODOMarker)
	}
	return nil
}
