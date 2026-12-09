package pgmigrate

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4/source/iofs"
)

func TestStatementHash(t *testing.T) {
	base := statementHash([]byte("CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY);"))
	for _, same := range []string{
		"-- a comment\ncreate table if not exists notes (\n\tid uuid primary key\n)",
		"/* block */ CREATE  TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY) ; -- trailing",
	} {
		if got := statementHash([]byte(same)); got != base {
			t.Errorf("statementHash(%q) differs from the canonical form: comments, whitespace and keyword case must not count", same)
		}
	}
	for _, different := range []string{
		"CREATE TABLE IF NOT EXISTS reservations (id uuid PRIMARY KEY);",
		"CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY, title text);",
		`CREATE TABLE IF NOT EXISTS "Notes" (id uuid PRIMARY KEY);`,
	} {
		if got := statementHash([]byte(different)); got == base {
			t.Errorf("statementHash(%q) equals a different statement's", different)
		}
	}
}

func TestFileIdentities(t *testing.T) {
	src, err := iofs.New(fstest.MapFS{
		"000001_create_notes.up.sql":       {Data: []byte("CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY);")},
		"000001_create_notes.down.sql":     {Data: []byte("DROP TABLE IF EXISTS notes;")},
		"000003_create_notes_idx.up.sql":   {Data: []byte("CREATE INDEX IF NOT EXISTS notes_idx ON notes (id);")},
		"000003_create_notes_idx.down.sql": {Data: []byte("DROP INDEX IF EXISTS notes_idx;")},
	}, ".")
	if err != nil {
		t.Fatal(err)
	}
	files, err := fileIdentities(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[1].Name != "000001_create_notes" || files[3].Name != "000003_create_notes_idx" {
		t.Fatalf("files = %+v", files)
	}
	if files[3].stmt == nil || files[3].stmt.Name != "notes_idx" {
		t.Errorf("stmt of 000003 = %+v, want the classified CREATE INDEX", files[3].stmt)
	}
}

func TestCheckHistory(t *testing.T) {
	notes := identity{Name: "000001_create_notes", Hash: statementHash([]byte("CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY)"))}
	idx := identity{Name: "000002_create_notes_idx", Hash: statementHash([]byte("CREATE INDEX IF NOT EXISTS notes_idx ON notes (id)"))}
	files := map[uint]identity{1: notes, 2: idx}

	tests := []struct {
		name    string
		rows    []historyRow
		newest  uint
		wantErr []string
	}{
		{name: "empty history", newest: 2},
		{name: "matching history", rows: []historyRow{{1, notes}, {2, idx}}, newest: 2},
		{name: "partial history (backfilled gaps are unknown, accepted)", rows: []historyRow{{2, idx}}, newest: 2},
		{
			name:   "versions newer than this build are not checked",
			rows:   []historyRow{{1, notes}, {2, idx}, {3, identity{Name: "000003_newer", Hash: "x"}}},
			newest: 2,
		},
		{
			name:   "another app's migrations",
			rows:   []historyRow{{1, identity{Name: "000001_create_reservations", Hash: "aaaa"}}, {2, idx}},
			newest: 2,
			wantErr: []string{
				"version 1 was applied as 000001_create_reservations", "but db/migrations has 000001_create_notes",
				"Nothing was run", "another app or another checkout", "migrate force",
			},
		},
		{
			name:    "an applied file was edited",
			rows:    []historyRow{{1, identity{Name: notes.Name, Hash: "bbbb"}}},
			newest:  2,
			wantErr: []string{"version 1 (000001_create_notes) was applied with a different statement", "edited after it was applied"},
		},
		{
			name:    "a recorded version missing from the files",
			rows:    []historyRow{{1, notes}, {2, idx}, {3, identity{Name: "000003_gone", Hash: "c"}}},
			newest:  4,
			wantErr: []string{"version 3 was applied as 000003_gone", "has no migration 000003"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHistory(tt.rows, files, tt.newest)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrHistoryMismatch) {
				t.Fatalf("err = %v, want ErrHistoryMismatch", err)
			}
			for _, s := range tt.wantErr {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not contain %q", err, s)
				}
			}
		})
	}
}
