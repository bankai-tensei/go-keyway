package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
)

// decideReadOnly proves that the initial values of widgets' read-only
// fields (widgetFields: status:string:readonly, reviewed_at:time?:readonly)
// cannot stay undecided by accident, then decides them the way a developer
// would, before the generated tree is committed:
//
//  1. gen check (make lint) fails on the TODO(gen resource) above
//     initialWidgetState, naming the file;
//  2. the developer sets Status to "pending" (and keeps ReviewedAt nil)
//     and deletes the TODO: gen check passes;
//  3. the service test still expects the placeholder, so it fails with
//     the value that changed; the developer updates wantWidget and it
//     passes.
func decideReadOnly(ctx context.Context, dir string, env []string, prefix, store string) error {
	s := &scenarioEnv{ctx: ctx, dir: dir, env: env, prefix: prefix, store: store}
	fmt.Printf("%sread-only fields: deciding the initial values of widgets' status and reviewed_at\n", prefix)
	if err := s.fails([][]string{{"internal/service/widget.go", "TODO(gen resource) left over", "initial<R>State"}}, "go", "run", "./tools/gen", "check"); err != nil {
		return err
	}
	const svc = "internal/service/widget.go"
	b, err := os.ReadFile(s.path(svc))
	if err != nil {
		return err
	}
	todo := regexp.MustCompile(`(?s)\n//\n// TODO\(gen resource\).*?\n(func initialWidgetState\()`)
	if len(todo.FindAllIndex(b, -1)) != 1 {
		return fmt.Errorf("%s: no single TODO(gen resource) paragraph above initialWidgetState (did the template change?)", svc)
	}
	if err := os.WriteFile(s.path(svc), todo.ReplaceAll(b, []byte("\n$1")), 0o644); err != nil {
		return err
	}
	if err := s.setPlaceholder(svc); err != nil {
		return err
	}
	if err := s.ok("go", "run", "./tools/gen", "check"); err != nil {
		return err
	}
	test := []string{"go", "test", "-count=1", "-run", "^TestWidgetService_", "./internal/service/"}
	if err := s.fails([][]string{{"got", "Status:pending"}}, test[0], test[1:]...); err != nil {
		return err
	}
	if err := s.setPlaceholder("internal/service/widget_test.go"); err != nil {
		return err
	}
	return s.ok(test[0], test[1:]...)
}

// placeholder is the generated initial value of Status (a composite
// literal line, aligned by gofmt).
var placeholder = regexp.MustCompile(`(\n\t+Status: +)"",\n`)

// setPlaceholder replaces the single placeholder Status in rel with "pending".
func (s *scenarioEnv) setPlaceholder(rel string) error {
	b, err := os.ReadFile(s.path(rel))
	if err != nil {
		return err
	}
	if n := len(placeholder.FindAllIndex(b, -1)); n != 1 {
		return fmt.Errorf("%s: the placeholder Status: \"\" occurs %d times, want 1 (did the template change?)", rel, n)
	}
	return os.WriteFile(s.path(rel), placeholder.ReplaceAll(b, []byte(`$1"pending",`+"\n")), 0o644)
}
