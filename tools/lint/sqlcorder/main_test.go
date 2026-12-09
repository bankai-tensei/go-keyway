package main

import (
	"strings"
	"testing"
)

// testdata/outoforder is real sqlc output for db/queries/notes.sql with
// GetNote's published_at moved after updated_at; testdata/inorder is the
// output for the file as it is.
func TestCheck(t *testing.T) {
	got, err := Check("testdata/outoforder", "db/queries")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d problems, want 1: %q", len(got), got)
	}
	for _, want := range []string{
		"db/queries/notes.sql: query GetNote",
		"generated a separate type GetNoteRow instead of returning Note",
		"SELECT id, title, body, published_at, created_at, updated_at",
		"columns added by later migrations last",
	} {
		if !strings.Contains(got[0], want) {
			t.Errorf("message lacks %q:\n%s", want, got[0])
		}
	}

	got, err = Check("testdata/inorder", "db/queries")
	if err != nil || len(got) != 0 {
		t.Fatalf("in order: got %q, %v; want no problems", got, err)
	}
	got, err = Check("testdata/missing", "db/queries")
	if err != nil || len(got) != 0 {
		t.Fatalf("no sqlc output: got %q, %v; want no problems", got, err)
	}
}

func TestSelectList(t *testing.T) {
	got := selectList("-- name: X :one\nSELECT a, coalesce(b, c) AS d,\n  e\nFROM t WHERE x = (SELECT 1 FROM y)")
	want := []string{"a", "coalesce(b, c) AS d", "e"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("selectList = %q, want %q", got, want)
	}
}
