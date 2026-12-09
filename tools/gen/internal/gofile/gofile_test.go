package gofile

import (
	"strings"
	"testing"
)

func TestFormatGroupsAndPrunesImports(t *testing.T) {
	src := `package x
import (
	"github.com/bankai-tensei/go-keyway/internal/domain"
	"fmt"
	"github.com/google/uuid"
	"time"
)
var _ = domain.Note{}
var _ uuid.UUID
var _ = fmt.Sprint
`
	got, err := Format("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := `package x

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

var _ = domain.Note{}
var _ uuid.UUID
var _ = fmt.Sprint
`
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestInsert(t *testing.T) {
	src := "package x\n\ntype S struct {\n\tA int\n\t// gen:insert:f\n}\n"
	got, err := Insert("x.go", []byte(src), "f", "LongName string")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Format("x.go", got)
	if err != nil {
		t.Fatal(err)
	}
	want := "package x\n\ntype S struct {\n\tA        int\n\tLongName string\n\t// gen:insert:f\n}\n"
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	if _, err := Insert("x.go", out, "f", "LongName  string"); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Errorf("duplicate line: err = %v", err)
	}
	if _, err := Insert("x.go", out, "missing", "B int"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing marker: err = %v", err)
	}
	twice := strings.Replace(string(out), "}\n", "\t// gen:insert:f\n}\n", 1)
	if _, err := Insert("x.go", []byte(twice), "f", "B int"); err == nil || !strings.Contains(err.Error(), "appears 2 times") {
		t.Errorf("duplicate marker: err = %v", err)
	}
}
