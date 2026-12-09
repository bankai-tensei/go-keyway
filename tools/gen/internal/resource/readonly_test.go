package resource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Unlike resource_test.go, these tests do not use the samples, so they
// stay after gen remove-samples.

func TestReadOnlyFields(t *testing.T) {
	fields, err := ParseFields("title:string, status:string:readonly ,reviewed_at:time?:readonly,n:int?")
	if err != nil {
		t.Fatal(err)
	}
	type got struct {
		name               string
		readOnly, nullable bool
	}
	want := []got{{"title", false, false}, {"status", true, false}, {"reviewed_at", true, true}, {"n", false, true}}
	for i, f := range fields {
		if g := (got{f.Name, f.ReadOnly, f.Nullable}); g != want[i] {
			t.Errorf("field %d = %+v, want %+v", i, g, want[i])
		}
	}
	if s := FormatFields(fields); s != "title:string,status:string:readonly,reviewed_at:time?:readonly,n:int?" {
		t.Errorf("FormatFields = %q", s)
	}
	// The stores do not know the modifier: db/dynamo/*.yaml gets the type.
	if fields[2].Spec() != "time?" {
		t.Errorf("Spec = %q, want time?", fields[2].Spec())
	}
	r := &Resource{Fields: fields}
	if n := len(r.InputFields()); n != 2 || !r.HasReadOnly() || len(r.ReadOnlyFields()) != 2 || r.InputHasTime() {
		t.Errorf("InputFields %d, HasReadOnly %v, ReadOnlyFields %d, InputHasTime %v", n, r.HasReadOnly(), len(r.ReadOnlyFields()), r.InputHasTime())
	}
	if s := fields[1].ResponseSchema(""); !strings.HasSuffix(s, "\nreadOnly: true") {
		t.Errorf("ResponseSchema = %q, want readOnly", s)
	}
}

func TestInvalidReadOnlyFields(t *testing.T) {
	for spec, want := range map[string]string{
		"title:string,status:string!":           `written status:string:readonly, not with a trailing !`,
		"title:string,status:string:ro":         `unknown modifier "ro"`,
		"status:string:readonly,n:int:readonly": "at least one must be client-writable",
		"title:string,status:strin:readonly":    `unknown type "strin"`,
	} {
		_, err := ParseFields(spec)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseFields(%q) = %v, want %q", spec, err, want)
		}
	}
}

func TestLeftovers(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/service/widget.go", "package service\n\n// TODO(gen resource): decide.\nfunc initialWidgetState() {}\n")
	write("internal/service/other.go", "package service\n\n// TODO(gen job): not ours.\n")
	problems, err := Leftovers(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "internal/service/widget.go:3: TODO(gen resource) left over: ") || !strings.Contains(problems[0], "initial<R>State") {
		t.Errorf("Leftovers = %q", problems)
	}
	write("internal/service/widget.go", "package service\n\nfunc initialWidgetState() {}\n")
	if problems, err := Leftovers(root); err != nil || len(problems) != 0 {
		t.Errorf("after deleting the TODO: %q, %v", problems, err)
	}
}
