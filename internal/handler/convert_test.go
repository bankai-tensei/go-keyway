package handler

import "testing"

// TestConversions checks the helpers every generated handler uses (and keeps
// them in use in a tree without resources, after gen remove-samples).
func TestConversions(t *testing.T) {
	n := 7
	if value(&n) != 7 || value[int](nil) != 0 {
		t.Error("value")
	}
	if p := optional(7); p == nil || *p != 7 {
		t.Errorf("optional(7) = %v", p)
	}
	if optional("") != nil {
		t.Error(`optional("") is not nil`)
	}
}
