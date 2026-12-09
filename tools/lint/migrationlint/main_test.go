package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestLintFile(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want []string // substrings, one per expected problem, in order; nil = clean
	}{
		// Allowed
		{"create table", "CREATE TABLE IF NOT EXISTS notes (\n  id uuid PRIMARY KEY,\n  title varchar(255) NOT NULL,\n  published_at timestamptz\n);\n", nil},
		{"create table with comments", "-- notes\n/* the resource */\nCREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY); -- trailing\n", nil},
		{"create index", "CREATE INDEX IF NOT EXISTS notes_created_at_idx ON notes (created_at);", nil},
		{"create unique index", "CREATE UNIQUE INDEX IF NOT EXISTS notes_title_key ON notes (title);", nil},
		{"add column", "ALTER TABLE notes ADD COLUMN IF NOT EXISTS summary text;", nil},
		{"drop column", "ALTER TABLE notes DROP COLUMN IF EXISTS summary;", nil},
		{"drop table", "DROP TABLE IF EXISTS notes;", nil},
		{"drop index", "DROP INDEX IF EXISTS notes_created_at_idx;", nil},
		{"semicolon inside a string default is not a second statement",
			"CREATE TABLE IF NOT EXISTS t (id uuid PRIMARY KEY, s text NOT NULL DEFAULT 'a;b');", nil},
		{"column named serial is fine", "CREATE TABLE IF NOT EXISTS t (id uuid PRIMARY KEY, serial varchar(255));", nil},

		// Statement count
		{"empty", "-- nothing here\n", []string{"is empty"}},
		{"two statements", "CREATE TABLE IF NOT EXISTS a (id uuid);\nCREATE TABLE IF NOT EXISTS b (id uuid);", []string{"has 2 statements"}},
		{"ddl plus dml", "CREATE TABLE IF NOT EXISTS a (id uuid);\nINSERT INTO a VALUES (gen_random_uuid());", []string{"has 2 statements"}},
		{"unterminated", "CREATE TABLE IF NOT EXISTS a (s text DEFAULT 'oops);", []string{"cannot be split"}},

		// Idempotence
		{"create table without if not exists", "CREATE TABLE notes (id uuid PRIMARY KEY);", []string{"CREATE TABLE IF NOT EXISTS notes"}},
		{"create index without if not exists", "CREATE INDEX i ON t (a);", []string{"CREATE INDEX IF NOT EXISTS i"}},
		{"create unique index without if not exists", "CREATE UNIQUE INDEX i ON t (a);", []string{"CREATE UNIQUE INDEX IF NOT EXISTS i"}},
		{"unnamed index", "CREATE INDEX ON t (a);", []string{"name the index"}},
		{"add column without if not exists", "ALTER TABLE t ADD COLUMN c text;", []string{"ADD COLUMN IF NOT EXISTS c"}},
		{"add without column keyword", "ALTER TABLE t ADD c text;", []string{"write ADD COLUMN explicitly"}},
		{"drop column without if exists", "ALTER TABLE t DROP COLUMN c;", []string{"DROP COLUMN IF EXISTS c"}},
		{"drop without column keyword", "ALTER TABLE t DROP c;", []string{"write DROP COLUMN explicitly"}},
		{"drop table without if exists", "DROP TABLE t;", []string{"DROP TABLE IF EXISTS t"}},
		{"drop index without if exists", "DROP INDEX i;", []string{"DROP INDEX IF EXISTS i"}},

		// DSQL restrictions on allowed kinds
		{"concurrently", "CREATE INDEX CONCURRENTLY IF NOT EXISTS i ON t (a);", []string{"CONCURRENTLY is not allowed"}},
		{"drop index concurrently", "DROP INDEX CONCURRENTLY IF EXISTS i;", []string{"CONCURRENTLY is not allowed"}},
		{"hand-written async", "CREATE INDEX ASYNC IF NOT EXISTS i ON t (a);", []string{"do not write ASYNC"}},
		{"temp table", "CREATE TEMP TABLE IF NOT EXISTS t (id uuid);", []string{"CREATE TEMP TABLE is not allowed"}},
		{"temporary table", "CREATE TEMPORARY TABLE IF NOT EXISTS t (id uuid);", []string{"CREATE TEMPORARY TABLE is not allowed"}},
		{"unlogged table", "CREATE UNLOGGED TABLE IF NOT EXISTS t (id uuid);", []string{"CREATE UNLOGGED TABLE is not allowed"}},
		{"create table as", "CREATE TABLE IF NOT EXISTS t AS SELECT * FROM notes;", []string{"without a column list"}},
		{"add column not null", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c text NOT NULL;", []string{"NOT NULL is not supported"}},
		{"add column default", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c bigint DEFAULT 0;", []string{"DEFAULT is not supported"}},
		{"add column not null default", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c bigint NOT NULL DEFAULT 0;", []string{"NOT NULL is not supported", "DEFAULT is not supported"}},
		{"array column in create table", "CREATE TABLE IF NOT EXISTS t (id uuid, tags text[]);", []string{"column tags has an array type"}},
		{"array keyword", "CREATE TABLE IF NOT EXISTS t (id uuid, n int ARRAY);", []string{"column n has an array type"}},
		{"array column in add column", "ALTER TABLE t ADD COLUMN IF NOT EXISTS tags text[];", []string{"column tags has an array type"}},
		{"serial", "CREATE TABLE IF NOT EXISTS t (id serial PRIMARY KEY);", []string{"column id is serial"}},
		{"bigserial", "CREATE TABLE IF NOT EXISTS t (id bigserial PRIMARY KEY);", []string{"column id is serial"}},
		{"add column primary key", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c uuid PRIMARY KEY;", []string{"ADD COLUMN … PRIMARY KEY is not supported"}},
		{"add column unique", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c text UNIQUE;", []string{"ADD COLUMN … UNIQUE is not supported"}},
		{"add column references", "ALTER TABLE t ADD COLUMN IF NOT EXISTS note_id uuid REFERENCES notes (id);", []string{"ADD COLUMN … REFERENCES is not supported"}},
		{"add column check", "ALTER TABLE t ADD COLUMN IF NOT EXISTS n int CHECK (n > 0);", []string{"ADD COLUMN … CHECK is not supported"}},
		{"add column named constraint", "ALTER TABLE t ADD COLUMN IF NOT EXISTS n int CONSTRAINT n_pos CHECK (n > 0);", []string{"ADD COLUMN … CHECK is not supported"}},
		{"add column generated", "ALTER TABLE t ADD COLUMN IF NOT EXISTS n int GENERATED ALWAYS AS (m + 1) STORED;", []string{"ADD COLUMN … GENERATED is not supported"}},
		{"add column constraint words in a string are data", "ALTER TABLE t ADD COLUMN IF NOT EXISTS c varchar(255) COLLATE \"C\";", nil},
		{"index using gin", "CREATE INDEX IF NOT EXISTS i ON t USING gin (doc);", []string{"USING gin is not supported"}},
		{"index using GIST", "CREATE INDEX IF NOT EXISTS i ON ONLY t USING GIST (geom);", []string{"USING gist is not supported"}},
		{"index using hash", "CREATE UNIQUE INDEX IF NOT EXISTS i ON t USING hash (a);", []string{"USING hash is not supported"}},
		{"index using btree", "CREATE INDEX IF NOT EXISTS i ON t USING btree (a);", nil},
		{"partitioned table", "CREATE TABLE IF NOT EXISTS t (id uuid PRIMARY KEY, at timestamptz) PARTITION BY RANGE (at);", []string{"PARTITION BY is not supported"}},
		{"several actions", "ALTER TABLE t ADD COLUMN IF NOT EXISTS a text, ADD COLUMN IF NOT EXISTS b text;", []string{"more than one thing"}},
		{"several tables", "DROP TABLE IF EXISTS a, b;", []string{"more than one thing"}},

		// Not on the allow-list
		{"insert", "INSERT INTO notes (id) VALUES ('0190...');", []string{"INSERT is not allowed"}},
		{"update", "UPDATE notes SET title = 'x';", []string{"UPDATE is not allowed"}},
		{"delete", "DELETE FROM notes;", []string{"DELETE is not allowed"}},
		{"with", "WITH x AS (SELECT 1) DELETE FROM notes;", []string{"WITH is not allowed"}},
		{"truncate", "TRUNCATE notes;", []string{"TRUNCATE is not supported"}},
		{"begin", "BEGIN;", []string{"remove transaction control"}},
		{"trigger", "CREATE TRIGGER trg BEFORE INSERT ON notes FOR EACH ROW EXECUTE FUNCTION f();", []string{"CREATE TRIGGER is not allowed"}},
		{"function with dollar body", "CREATE OR REPLACE FUNCTION f() RETURNS void AS $$ BEGIN; INSERT INTO x VALUES (1); END $$ LANGUAGE plpgsql;", []string{"CREATE OR REPLACE FUNCTION is not allowed"}},
		{"extension", "CREATE EXTENSION IF NOT EXISTS pgcrypto;", []string{"does not support extensions"}},
		{"type", "CREATE TYPE mood AS ENUM ('happy');", []string{"does not support CREATE TYPE"}},
		{"sequence", "CREATE SEQUENCE IF NOT EXISTS s;", []string{"uuid primary keys"}},
		{"temp view", "CREATE TEMP VIEW v AS SELECT 1;", []string{"no temporary objects"}},
		{"alter column type", "ALTER TABLE notes ALTER COLUMN title TYPE text;", []string{"cannot change column types"}},
		{"add constraint", "ALTER TABLE notes ADD CONSTRAINT notes_title_key UNIQUE (title);", []string{"only ADD COLUMN is allowed"}},
		{"rename", "ALTER TABLE notes RENAME COLUMN title TO name;", []string{"ALTER TABLE … RENAME is not allowed"}},
		{"create view", "CREATE VIEW v AS SELECT 1;", []string{"CREATE VIEW is not allowed in migrations"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lintFile("000001_x.up.sql", tt.sql)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d problems, want %d:\n%s", len(got), len(tt.want), show(got))
			}
			for i, w := range tt.want {
				if !strings.Contains(got[i].msg, w) {
					t.Errorf("problem %d = %q, want it to contain %q", i, got[i].msg, w)
				}
			}
		})
	}
}

func TestLintFileLine(t *testing.T) {
	got := lintFile("000001_x.up.sql", "-- header\n\nDROP TABLE t;\n")
	if len(got) != 1 || got[0].line != 3 {
		t.Fatalf("got %s, want one problem on line 3", show(got))
	}
	if s := got[0].format("db/migrations"); !strings.HasPrefix(s, "db/migrations/000001_x.up.sql:3: ") {
		t.Errorf("format = %q", s)
	}
}

func TestLintNames(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{"none", nil, nil},
		{"one pair", []string{"000001_create_notes.up.sql", "000001_create_notes.down.sql"}, nil},
		{"two pairs", []string{"000001_a.up.sql", "000001_a.down.sql", "000002_b.up.sql", "000002_b.down.sql"}, nil},
		{"bad name", []string{"1_create_notes.up.sql"}, []string{"file name must be NNNNNN_name"}},
		{"upper case name", []string{"000001_CreateNotes.up.sql"}, []string{"file name must be NNNNNN_name"}},
		{"not sql", []string{"README.md"}, []string{"file name must be NNNNNN_name"}},
		{"does not start at 1", []string{"000002_a.up.sql", "000002_a.down.sql"}, []string{"version 000002 is out of sequence: expected 000001"}},
		{"gap", []string{"000001_a.up.sql", "000001_a.down.sql", "000003_c.up.sql", "000003_c.down.sql"}, []string{"version 000003 is out of sequence: expected 000002"}},
		{"duplicate version", []string{"000001_a.up.sql", "000001_a.down.sql", "000001_b.up.sql", "000001_b.down.sql"}, []string{"used by more than one migration"}},
		{"missing down", []string{"000001_a.up.sql"}, []string{"missing 000001_a.down.sql"}},
		{"missing up", []string{"000001_a.down.sql"}, []string{"missing 000001_a.up.sql"}},
		{"names differ", []string{"000001_a.up.sql", "000001_b.down.sql"}, []string{"have different names"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := lintNames(tt.files)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d problems, want %d:\n%s", len(got), len(tt.want), show(got))
			}
			for i, w := range tt.want {
				if !strings.Contains(got[i].msg, w) {
					t.Errorf("problem %d = %q, want it to contain %q", i, got[i].msg, w)
				}
			}
		})
	}
}

func TestLintDir(t *testing.T) {
	fsys := fstest.MapFS{
		".gitkeep":                     {},
		"000001_create_notes.up.sql":   {Data: []byte("CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY);")},
		"000001_create_notes.down.sql": {Data: []byte("DROP TABLE IF EXISTS notes;")},
		"000002_seed.up.sql":           {Data: []byte("INSERT INTO notes VALUES ('x');")},
		"000002_seed.down.sql":         {Data: []byte("DELETE FROM notes;")},
		"sub/x.sql":                    {Data: []byte("")},
	}
	got, err := lintDir(fsys)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"000002_seed.down.sql: DELETE", "000002_seed.up.sql: INSERT", "sub: unexpected directory"}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), show(got))
	}
	all := show(got)
	for _, w := range want {
		file, msg, _ := strings.Cut(w, ": ")
		found := false
		for _, p := range got {
			if p.file == file && strings.Contains(p.msg, msg) {
				found = true
			}
		}
		if !found {
			t.Errorf("no problem %q in:\n%s", w, all)
		}
	}
}

func show(ps []problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString("\t" + p.format(".") + "\n")
	}
	return b.String()
}
