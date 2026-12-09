package main

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	got, err := Check("testdata/mod", "./...")
	if err != nil {
		t.Fatal(err)
	}
	// In position order: file by file, line 9 before line 10.
	want := []struct{ prefix, hint string }{
		{"internal/service/gadget.go:22: type GadgetInput is used only by tests:", "no non-test code outside its own methods refers to it"},
		{"internal/service/gadget.go:24: method GadgetInput.validate is used only by tests:", "delete it and the tests the compiler then points at"},
		{"internal/service/gadget.go:31: method GadgetInput.gadget is used only by tests:", "delete it and the tests the compiler then points at"},
		{"internal/service/gadget.go:37: field GadgetService.newID is read only by tests ", "setting it in a constructor or literal does not count"},
		{"internal/service/gadget.go:38: field GadgetService.cache is read only by tests ", "setting it in a constructor or literal does not count"},
		{"internal/service/gadget.go:64: func normalize is used only by tests:", "delete it and the tests the compiler then points at"},
		{"internal/service/gadget.go:75: type Spy is used only by tests:", "own methods"},
		// servicetest sets Calls in a literal: that is not a read.
		{"internal/service/gadget.go:75: field Spy.Calls is never read, not even by tests ", "does not count"},
		{"internal/service/widget.go:13: WidgetService.Create is called only by tests:", "delete the method and the tests the compiler then points at"},
		{"internal/service/widget.go:20: WidgetService.Recount is called only by tests:", "delete the method and the tests the compiler then points at"},
		{"internal/service/widget.go:31: method WidgetService.helper is used only by tests:", "docs/agents/extending.md 「生成した操作を外す」"},
		{"internal/service/widget.go:46: method NoTx.Close is used only by tests:", "docs/agents/extending.md 「生成した操作を外す」"},
		{"internal/service/widget.go:49: WidgetService.Archive is not called anywhere, not even by tests:", "no handler, job, cron or other service method uses it"},
		// Only a test with the contract build tag calls it.
		{"internal/service/widget.go:52: WidgetService.Rebuild is called only by tests:", "docs/agents/extending.md 「生成した操作を外す」"},
		{"internal/service/widget.go:55: func orphan is not used anywhere, not even by tests:", "docs/agents/extending.md 「生成した操作を外す」"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w.prefix) || !strings.Contains(got[i], w.hint) {
			t.Errorf("problem %d:\n got  %s\n want %s ... %s ...", i, got[i], w.prefix, w.hint)
		}
	}
}

// TestCheckTestsDoNotCompile: halfway through removing an operation a test
// may still call what was deleted; the report then does not claim whether
// tests use the declaration.
func TestCheckTestsDoNotCompile(t *testing.T) {
	got, err := Check("testdata/brokentests", "./...")
	if err != nil {
		t.Fatal(err)
	}
	want := "internal/service/loan.go:8: LoanService.Create is not called outside tests (the tests do not compile, so whether they call it is unknown):"
	if len(got) != 1 || !strings.HasPrefix(got[0], want) {
		t.Fatalf("got:\n%s\nwant one problem starting with:\n%s", strings.Join(got, "\n"), want)
	}
}
