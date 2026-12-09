package jobcron

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// infraScheduleForms reads the cronScheduleForms list that addCron in
// infra/stack.go checks every expression against. It parses the source
// instead of importing infra (a separate module that needs Node for jsii),
// so the check runs in `make test`.
func infraScheduleForms(t *testing.T) []string {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "infra", "stack.go")
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var forms []string
	var usedByAddCron bool
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			for i, name := range n.Names {
				if name.Name != "cronScheduleForms" || i >= len(n.Values) {
					continue
				}
				lit, ok := n.Values[i].(*ast.CompositeLit)
				if !ok {
					t.Fatalf("%s: cronScheduleForms must be a []string literal", path)
				}
				for _, e := range lit.Elts {
					b, ok := e.(*ast.BasicLit)
					if !ok || b.Kind != token.STRING {
						t.Fatalf("%s: cronScheduleForms must list string literals", path)
					}
					s, _ := strconv.Unquote(b.Value)
					forms = append(forms, s)
				}
			}
		case *ast.FuncDecl:
			if n.Name.Name == "addCron" {
				ast.Inspect(n.Body, func(m ast.Node) bool {
					if id, ok := m.(*ast.Ident); ok && id.Name == "cronScheduleForms" {
						usedByAddCron = true
					}
					return true
				})
			}
		}
		return true
	})
	if len(forms) == 0 {
		t.Fatalf("%s: no cronScheduleForms list found", path)
	}
	if !usedByAddCron {
		t.Fatalf("%s: addCron does not check expressions against cronScheduleForms", path)
	}
	return forms
}

// TestScheduleFormsMatchInfra: the generator accepts exactly the schedule
// forms that addCron in infra/stack.go accepts. Without it, `gen cron`
// could write a schedule that makes `cdk synth` panic (it once accepted
// at(...), which addCron rejects).
func TestScheduleFormsMatchInfra(t *testing.T) {
	infra := infraScheduleForms(t)
	if !slices.Equal(infra, scheduleForms) {
		t.Fatalf("infra/stack.go cronScheduleForms %q != generator scheduleForms %q", infra, scheduleForms)
	}
	for _, ex := range scheduleExamples {
		if err := ValidateSchedule(ex); err != nil {
			t.Errorf("generator rejects its own example %q: %v", ex, err)
		}
		if !slices.ContainsFunc(infra, func(p string) bool { return strings.HasPrefix(ex, p) }) {
			t.Errorf("addCron would reject the generator's example %q", ex)
		}
	}
	// Every form has at least one example, so a form added on one side
	// only is caught above.
	for _, p := range scheduleForms {
		if !slices.ContainsFunc(scheduleExamples, func(ex string) bool { return strings.HasPrefix(ex, p) }) {
			t.Errorf("no schedule example for form %q", p)
		}
	}
}
