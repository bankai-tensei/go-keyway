package resource

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestExtensions(t *testing.T) {
	root := t.TempDir()
	files := []string{
		// notes' own (generated) files: not extensions.
		"internal/service/note.go", "internal/service/note_test.go", "db/queries/notes.sql",
		"internal/repository/pg/note.go", "internal/repository/pg/note_contract_test.go",
		"db/migrations/000001_create_notes.up.sql", "db/migrations/000001_create_notes.down.sql",
		// notes' extensions.
		"internal/service/note_index.go", "internal/service/note_index_test.go",
		"internal/service/servicetest/note_index.go", "internal/repository/pg/note_index.go",
		"internal/repository/pg/note_index_contract_test.go", "db/queries/note_index.sql",
		"internal/domain/note_index.go", "internal/app/note_index_test.go",
		"db/migrations/000002_create_note_index.up.sql", "db/migrations/000002_create_note_index.down.sql",
		"db/migrations/000003_create_notes_created_at_idx.up.sql",
		"db/migrations/000005_add_notes_pinned.up.sql",
		// note_tags' files and extensions: a longer resource name wins.
		"internal/service/note_tag.go", "internal/service/note_tag_count.go",
		"db/migrations/000004_create_note_tags.up.sql", "db/migrations/000006_create_note_tags_idx.up.sql",
		// Not following the rule: left alone.
		"internal/service/notebook.go", "internal/handler/note_extra.go", "db/queries/noteworthy.sql",
	}
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := New(Spec{Name: "notes", Store: StorePG, Fields: "title:string"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Extensions(root, r, []string{"note_tag", "note_tags", "bookmark", "bookmarks"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"db/migrations/000002_create_note_index.down.sql",
		"db/migrations/000002_create_note_index.up.sql",
		"db/migrations/000003_create_notes_created_at_idx.up.sql",
		"db/migrations/000005_add_notes_pinned.up.sql",
		"db/queries/note_index.sql",
		"internal/app/note_index_test.go",
		"internal/domain/note_index.go",
		"internal/repository/pg/note_index.go",
		"internal/repository/pg/note_index_contract_test.go",
		"internal/service/note_index.go",
		"internal/service/note_index_test.go",
		"internal/service/servicetest/note_index.go",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Extensions =\n%q\nwant\n%q", got, want)
	}
}
