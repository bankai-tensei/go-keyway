package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Mistake scenarios, run after the generated tree passed everything. Each
// starts from the committed generated tree, makes one mistake an agent
// makes, and asserts that a machine check fails with a message that names
// what to fix (AGENTS.md: mistakes are caught by machines, not prose).
//
//   - dropped field (pg): a column added in a migration, the OpenAPI
//     schemas and db/queries only. First listed out of table order:
//     make generate fails (sqlcorder). Then in order: keywaylint's
//     allfields names the field in the handler and the pg repository.
//   - dropped field (dynamo): an attribute added in db/dynamo, the OpenAPI
//     schemas and domain only: allfields names the field in the service
//     and the handler, and the contract harness rejects the harness that
//     does not populate it.
//   - removed operation (both): POST /widgets removed from the OpenAPI
//     spec: the compiler names the handler method; once it is deleted,
//     deadservice names WidgetService.Create; once that is deleted, the
//     compiler names its tests. With PUT /widgets/{id} removed as well,
//     gen check names the leftover WidgetInput schema.
//   - job used before it is generated (both): a service already builds
//     domain.NotifyWidgetJob before `gen job notify_widget` runs. Without
//     fields, the generated payload makes the tree build: gen job
//     succeeds and says the tree was broken before. With a field, the
//     tree still does not build: gen job keeps the files, blames the code
//     written before (not the generator) and names the unknown field;
//     adding the field to the payload makes it build.

type scenarioEnv struct {
	ctx    context.Context
	dir    string
	env    []string
	prefix string
	store  string
}

func runScenarios(ctx context.Context, dir string, env []string, prefix, store string) error {
	s := &scenarioEnv{ctx: ctx, dir: dir, env: env, prefix: prefix, store: store}
	scenarios := []struct {
		name string
		run  func() error
	}{
		{"removed operation", s.removedOperation},
		{"job used before it is generated", s.jobUsedFirst},
	}
	if store == "pg" {
		scenarios = append([]struct {
			name string
			run  func() error
		}{{"dropped field (pg)", s.droppedFieldPG}}, scenarios...)
	} else {
		scenarios = append([]struct {
			name string
			run  func() error
		}{{"dropped field (dynamo)", s.droppedFieldDynamo}}, scenarios...)
	}
	for _, sc := range scenarios {
		fmt.Printf("%sscenario: %s\n", prefix, sc.name)
		if err := s.reset(); err != nil {
			return err
		}
		if err := sc.run(); err != nil {
			return fmt.Errorf("scenario %q: %w", sc.name, err)
		}
	}
	return s.reset()
}

// reset restores the committed generated tree.
func (s *scenarioEnv) reset() error {
	for _, args := range [][]string{{"checkout", "-q", "--", "."}, {"clean", "-fdq"}} {
		if _, err := s.cmd("git", args...); err != nil {
			return err
		}
	}
	return nil
}

// cmd runs a command in the copy and returns its combined output.
func (s *scenarioEnv) cmd(name string, args ...string) (string, error) {
	c := exec.CommandContext(s.ctx, name, args...)
	c.Dir, c.Env = s.dir, s.env
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	fmt.Printf("%s$ %s\n", s.prefix, strings.Join(append([]string{name}, args...), " "))
	err := c.Run()
	for _, l := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		if l != "" {
			fmt.Printf("%s  %s\n", s.prefix, l)
		}
	}
	if err != nil {
		return out.String(), fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out.String(), nil
}

func (s *scenarioEnv) ok(name string, args ...string) error {
	_, err := s.cmd(name, args...)
	return err
}

// fails runs a command that must fail, with every want on one output line:
// want[0] is a file the line names, the rest are substrings.
func (s *scenarioEnv) fails(wants [][]string, name string, args ...string) error {
	out, err := s.cmd(name, args...)
	if err == nil {
		return fmt.Errorf("`%s %s` succeeded; the mistake must make it fail", name, strings.Join(args, " "))
	}
	var missing []string
	for _, w := range wants {
		found := false
		for _, l := range strings.Split(out, "\n") {
			all := true
			for _, part := range w {
				all = all && strings.Contains(l, part)
			}
			if all {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, strings.Join(w, " … "))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("`%s %s` failed, but no output line says:\n  %s", name, strings.Join(args, " "), strings.Join(missing, "\n  "))
	}
	fmt.Printf("%s  (failed as expected)\n", s.prefix)
	return nil
}

func (s *scenarioEnv) path(rel string) string { return filepath.Join(s.dir, filepath.FromSlash(rel)) }

// edit replaces each old with new exactly n times in rel.
func (s *scenarioEnv) edit(rel string, n int, pairs ...string) error {
	b, err := os.ReadFile(s.path(rel))
	if err != nil {
		return err
	}
	src := string(b)
	for i := 0; i < len(pairs); i += 2 {
		if c := strings.Count(src, pairs[i]); c != n {
			return fmt.Errorf("%s: %q occurs %d times, want %d (did the template change?)", rel, pairs[i], c, n)
		}
		src = strings.ReplaceAll(src, pairs[i], pairs[i+1])
	}
	return os.WriteFile(s.path(rel), []byte(src), 0o644)
}

// --------------------------------------------------------------- scenarios

func (s *scenarioEnv) droppedFieldPG() error {
	// The migration.
	ups, err := filepath.Glob(s.path("db/migrations/*.up.sql"))
	if err != nil {
		return err
	}
	sort.Strings(ups)
	var last int
	if _, err := fmt.Sscanf(filepath.Base(ups[len(ups)-1]), "%06d", &last); err != nil {
		return err
	}
	base := fmt.Sprintf("db/migrations/%06d_add_widgets_shelf", last+1)
	if err := os.WriteFile(s.path(base+".up.sql"), []byte("ALTER TABLE widgets ADD COLUMN IF NOT EXISTS shelf text\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(s.path(base+".down.sql"), []byte("ALTER TABLE widgets DROP COLUMN IF EXISTS shelf\n"), 0o644); err != nil {
		return err
	}
	if err := s.addProperty("shelf", "Widget", "WidgetInput"); err != nil {
		return err
	}
	// The queries, with shelf listed before created_at in the SELECTs.
	q := "db/queries/widgets.sql"
	if err := s.edit(q, 1,
		"updated_at)\nVALUES", "updated_at, shelf)\nVALUES",
		"@updated_at);", "@updated_at, @shelf);",
		"updated_at = @updated_at\nWHERE", "updated_at = @updated_at, shelf = @shelf\nWHERE"); err != nil {
		return err
	}
	if err := s.edit(q, 3, ", created_at, updated_at\nFROM", ", shelf, created_at, updated_at\nFROM"); err != nil {
		return err
	}
	if err := s.fails([][]string{
		{"db/queries/widgets.sql: query GetWidget selects every column", "generated a separate type GetWidgetRow instead of returning Widget"},
		{"db/queries/widgets.sql: query ListWidgets selects every column"},
		{"SELECT id, url,", "created_at, updated_at, shelf"},
		{"internal/gen/pg was restored to what it was before this run"},
		{"then run make generate again"},
	}, "make", "generate"); err != nil {
		return err
	}
	// The failed run left no broken generated code behind.
	gens, err := filepath.Glob(s.path("internal/gen/pg/*.go"))
	if err != nil {
		return err
	}
	for _, g := range gens {
		if b, err := os.ReadFile(g); err != nil {
			return err
		} else if bytes.Contains(b, []byte("GetWidgetRow")) {
			return fmt.Errorf("make generate failed but left %s with GetWidgetRow (internal/gen/pg must be restored)", g)
		}
	}
	// In table order: generate and build pass, lint names every drop.
	if err := s.edit(q, 3, ", shelf, created_at, updated_at\nFROM", ", created_at, updated_at, shelf\nFROM"); err != nil {
		return err
	}
	if err := s.ok("make", "generate"); err != nil {
		return err
	}
	if err := s.ok("go", "build", "./..."); err != nil {
		return err
	}
	return s.fails([][]string{
		{"internal/handler/widget.go", "allfields: this api.Widget literal does not set Shelf"},
		{"internal/handler/widget.go", "allfields: widgetInput never reads b.Shelf (of api.WidgetInput)"},
		{"internal/repository/pg/widget.go", "allfields: this pggen.CreateWidgetParams literal does not set Shelf"},
		{"internal/repository/pg/widget.go", "allfields: this pggen.UpdateWidgetParams literal does not set Shelf"},
		{"internal/repository/pg/widget.go", "allfields: widgetFromRow never reads row.Shelf (of pggen.Widget)"},
	}, "go", "run", "./tools/lint/keywaylint", "./...")
}

func (s *scenarioEnv) droppedFieldDynamo() error {
	if err := s.addProperty("shelf", "Widget", "WidgetInput"); err != nil {
		return err
	}
	if err := s.edit("db/dynamo/widgets.yaml", 1, "  created_at: time\n", "  shelf: text?\n  created_at: time\n"); err != nil {
		return err
	}
	// domain.Widget gets the field at the same position, so the item ⇄
	// domain conversions compile; nothing else is changed.
	b, err := os.ReadFile(s.path("internal/domain/widget.go"))
	if err != nil {
		return err
	}
	re := regexp.MustCompile(`\n\tCreatedAt +time\.Time\n`)
	if len(re.FindAllIndex(b, -1)) != 1 {
		return errors.New("internal/domain/widget.go: no single CreatedAt field (did the template change?)")
	}
	b = re.ReplaceAll(b, []byte("\n\tShelf *string\n\tCreatedAt time.Time\n"))
	if b, err = format.Source(b); err != nil {
		return err
	}
	if err := os.WriteFile(s.path("internal/domain/widget.go"), b, 0o644); err != nil {
		return err
	}
	if err := s.ok("make", "generate"); err != nil {
		return err
	}
	if err := s.ok("go", "build", "./..."); err != nil {
		return err
	}
	if err := s.fails([][]string{
		{"internal/service/widget.go", "allfields: this domain.Widget literal does not set Shelf"},
		{"internal/handler/widget.go", "allfields: this api.Widget literal does not set Shelf"},
		{"internal/handler/widget.go", "allfields: widgetInput never reads b.Shelf (of api.WidgetInput)"},
	}, "go", "run", "./tools/lint/keywaylint", "./..."); err != nil {
		return err
	}
	// The contract harness does not populate the new field.
	return s.fails([][]string{
		{"the Harness is wrong"},
		{"Shelf"},
	}, "go", "test", "-tags", "contract", "-count=1", "-run", "^TestWidgetContract$", "./internal/repository/dynamo/")
}

func (s *scenarioEnv) removedOperation() error {
	if err := s.removeOperation("/widgets", "post"); err != nil {
		return err
	}
	if err := s.ok("make", "generate"); err != nil {
		return err
	}
	if err := s.fails([][]string{{"internal/handler/widget.go", "CreateWidget"}}, "go", "build", "./..."); err != nil {
		return err
	}
	if err := s.deleteMethod("internal/handler/widget.go", "WidgetHandler", "CreateWidget"); err != nil {
		return err
	}
	if err := s.ok("go", "build", "./..."); err != nil {
		return err
	}
	if err := s.fails([][]string{{"internal/service/widget.go", "WidgetService.Create is called only by tests"}}, "go", "run", "./tools/lint/deadservice", "./..."); err != nil {
		return err
	}
	if err := s.deleteMethod("internal/service/widget.go", "WidgetService", "Create"); err != nil {
		return err
	}
	if err := s.ok("go", "build", "./..."); err != nil {
		return err
	}
	if err := s.fails([][]string{{"internal/service/widget_test.go", "Create"}}, "go", "vet", "./internal/service/"); err != nil {
		return err
	}
	// PUT /widgets/{id} removed too: no operation uses WidgetInput any more.
	if err := s.removeOperation("/widgets/{id}", "put"); err != nil {
		return err
	}
	return s.fails([][]string{{"api/openapi.yaml: components.schemas.WidgetInput is not used by any operation"}}, "go", "run", "./tools/gen", "check")
}

func (s *scenarioEnv) jobUsedFirst() error {
	const use = "internal/service/widget_notify.go"
	write := func(literal string) error {
		src := "package service\n\nimport (\n\t\"github.com/google/uuid\"\n\n\t\"github.com/bankai-tensei/go-keyway/internal/domain\"\n)\n\n" +
			"func notifyWidgetPayload(id uuid.UUID) domain.JobPayload { _ = id; return " + literal + " }\n"
		return os.WriteFile(s.path(use), []byte(src), 0o644)
	}
	gen := []string{"run", "./tools/gen", "job", "notify_widget", "--service=widget"}

	// The service uses the empty payload: generating it fixes the tree.
	if err := write("domain.NotifyWidgetJob{}"); err != nil {
		return err
	}
	if err := s.fails([][]string{{"undefined: domain.NotifyWidgetJob"}}, "go", "build", "./..."); err != nil {
		return err
	}
	out, err := s.cmd("go", gen...)
	if err != nil {
		return fmt.Errorf("gen job must succeed when the generated payload is what the tree lacked: %w", err)
	}
	if !strings.Contains(out, "did not build before generation; it builds now") {
		return errors.New("gen job did not say that the tree was broken before generation")
	}

	// The service sets a field the generated (empty) payload lacks.
	if err := s.reset(); err != nil {
		return err
	}
	if err := write("domain.NotifyWidgetJob{WidgetID: id}"); err != nil {
		return err
	}
	if err := s.fails([][]string{
		{"already broken before generation"},
		{use, "unknown field WidgetID"},
		{"generated files are KEPT"},
		{"created  internal/domain/job_notify_widget.go"},
	}, "go", gen...); err != nil {
		return err
	}
	if err := s.edit("internal/domain/job_notify_widget.go", 1,
		"package domain\n", "package domain\n\nimport \"github.com/google/uuid\"\n",
		"// TODO(gen job): add the IDs the job needs, e.g. WidgetID uuid.UUID `json:\"widget_id\"`.", "WidgetID uuid.UUID `json:\"widget_id\"`"); err != nil {
		return err
	}
	if err := s.ok("go", "build", "./..."); err != nil {
		return err
	}
	return s.ok("go", "test", "./internal/app", "-run", "^(TestJobsMatchInfra|TestJob_NotifyWidget)$")
}

// ------------------------------------------------------------------ edits

// mapGet returns the value node of key in a mapping node.
func mapGet(m *yaml.Node, key string) *yaml.Node {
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

func (s *scenarioEnv) editSpec(f func(root *yaml.Node) error) error {
	p := s.path("api/openapi.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	if err := f(doc.Content[0]); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	return os.WriteFile(p, out.Bytes(), 0o644)
}

// addProperty adds a nullable string property to each schema.
func (s *scenarioEnv) addProperty(prop string, schemas ...string) error {
	return s.editSpec(func(root *yaml.Node) error {
		for _, name := range schemas {
			props := mapGet(mapGet(mapGet(mapGet(root, "components"), "schemas"), name), "properties")
			if props == nil {
				return fmt.Errorf("api/openapi.yaml: components.schemas.%s.properties not found", name)
			}
			props.Content = append(props.Content,
				&yaml.Node{Kind: yaml.ScalarNode, Value: prop},
				&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Value: "type"}, {Kind: yaml.ScalarNode, Value: "string"},
					{Kind: yaml.ScalarNode, Value: "nullable"}, {Kind: yaml.ScalarNode, Value: "true", Tag: "!!bool"},
				}})
		}
		return nil
	})
}

func (s *scenarioEnv) removeOperation(path, method string) error {
	return s.editSpec(func(root *yaml.Node) error {
		ops := mapGet(mapGet(root, "paths"), path)
		if ops == nil {
			return fmt.Errorf("api/openapi.yaml: paths.%s not found", path)
		}
		for i := 0; i+1 < len(ops.Content); i += 2 {
			if ops.Content[i].Value == method {
				ops.Content = slices.Delete(ops.Content, i, i+2)
				return nil
			}
		}
		return fmt.Errorf("api/openapi.yaml: paths.%s.%s not found", path, method)
	})
}

// deleteMethod removes the method recv.name (and its comments) from rel.
func (s *scenarioEnv) deleteMethod(rel, recv, name string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, s.path(rel), nil, parser.ParseComments)
	if err != nil {
		return err
	}
	for i, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != name || fd.Recv == nil || len(fd.Recv.List) != 1 {
			continue
		}
		t := fd.Recv.List[0].Type
		if st, ok := t.(*ast.StarExpr); ok {
			t = st.X
		}
		if id, ok := t.(*ast.Ident); !ok || id.Name != recv {
			continue
		}
		start, end := fd.Pos(), fd.End()
		if fd.Doc != nil {
			start = fd.Doc.Pos()
		}
		f.Decls = slices.Delete(f.Decls, i, i+1)
		f.Comments = slices.DeleteFunc(f.Comments, func(c *ast.CommentGroup) bool { return c.Pos() >= start && c.End() <= end })
		var out bytes.Buffer
		if err := format.Node(&out, fset, f); err != nil {
			return err
		}
		return os.WriteFile(s.path(rel), out.Bytes(), 0o644)
	}
	return fmt.Errorf("%s: method (%s).%s not found", rel, recv, name)
}
