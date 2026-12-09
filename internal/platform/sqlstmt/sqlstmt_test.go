package sqlstmt

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		name  string
		src   string
		want  []string // statement texts
		lines []int
	}{
		{"empty", "", nil, nil},
		{"only comments and semicolons", "-- a\n/* b */ ;\n;", nil, nil},
		{"one without semicolon", "CREATE TABLE t (id uuid)", []string{"CREATE TABLE t (id uuid)"}, []int{1}},
		{"two", "SELECT 1;\n\nSELECT 2;", []string{"SELECT 1", "SELECT 2"}, []int{1, 3}},
		{"leading comment is not part of the text", "-- create it\nCREATE TABLE t (id uuid);", []string{"CREATE TABLE t (id uuid)"}, []int{2}},
		{"semicolon in line comment", "SELECT 1 -- ; not a boundary\n;", []string{"SELECT 1"}, []int{1}},
		{"semicolon in block comment", "SELECT /* ; */ 1;", []string{"SELECT /* ; */ 1"}, []int{1}},
		{"nested block comment", "SELECT /* a /* ; */ ; */ 1;", []string{"SELECT /* a /* ; */ ; */ 1"}, []int{1}},
		{"semicolon in string", "SELECT 'a;b''c;';SELECT 2", []string{"SELECT 'a;b''c;'", "SELECT 2"}, []int{1, 1}},
		{"semicolon in E string with backslash quote", `SELECT E'a\';b';SELECT 2`, []string{`SELECT E'a\';b'`, "SELECT 2"}, []int{1, 1}},
		{"semicolon in quoted identifier", `CREATE TABLE "a;""b" (id uuid);`, []string{`CREATE TABLE "a;""b" (id uuid)`}, []int{1}},
		{"dollar quoting", "SELECT $$a;b$$; SELECT $fn$ x $$ ; $fn$;", []string{"SELECT $$a;b$$", "SELECT $fn$ x $$ ; $fn$"}, []int{1, 1}},
		{"parameter is not a dollar quote", "SELECT $1; SELECT $2", []string{"SELECT $1", "SELECT $2"}, []int{1, 1}},
		{"dash dash inside string", "SELECT '--';", []string{"SELECT '--'"}, []int{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmts, err := Split(tt.src)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			var lines []int
			for _, s := range stmts {
				got = append(got, s.Text)
				lines = append(lines, s.Line)
				if tt.src[s.Pos:s.Pos+len(s.Text)] != s.Text {
					t.Errorf("Pos %d does not locate %q", s.Pos, s.Text)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("texts = %q, want %q", got, tt.want)
			}
			if !reflect.DeepEqual(lines, tt.lines) {
				t.Errorf("lines = %v, want %v", lines, tt.lines)
			}
		})
	}
}

func TestSplitErrors(t *testing.T) {
	for _, src := range []string{
		"SELECT 'abc",
		`SELECT "abc`,
		"SELECT /* abc",
		"SELECT /* a /* b */",
		"SELECT $$abc",
		"SELECT $x$abc$y$",
		`SELECT E'abc\'`,
	} {
		if _, err := Split(src); err == nil {
			t.Errorf("Split(%q) = nil error, want unterminated error", src)
		}
	}
}

func one(t *testing.T, sql string) Statement {
	t.Helper()
	stmts, err := Split(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 1 {
		t.Fatalf("%q: %d statements, want 1", sql, len(stmts))
	}
	return stmts[0]
}

func TestClassify(t *testing.T) {
	tests := []struct {
		sql  string
		want Info
	}{
		// CREATE TABLE
		{"CREATE TABLE IF NOT EXISTS notes (id uuid PRIMARY KEY, title varchar(255) NOT NULL)",
			Info{Kind: KindCreateTable, Verb: "CREATE TABLE", IfExists: true, Name: "notes"}},
		{`create table public."Notes" (id uuid)`,
			Info{Kind: KindCreateTable, Verb: "CREATE TABLE", Name: `public."Notes"`}},
		{"CREATE TEMP TABLE IF NOT EXISTS t (id uuid)",
			Info{Kind: KindCreateTable, Verb: "CREATE TEMP TABLE", IfExists: true, Name: "t", Modifier: "TEMP"}},
		{"CREATE GLOBAL TEMPORARY TABLE t (id uuid)",
			Info{Kind: KindCreateTable, Verb: "CREATE GLOBAL TEMPORARY TABLE", Name: "t", Modifier: "GLOBAL TEMPORARY"}},
		{"CREATE UNLOGGED TABLE t (id uuid)",
			Info{Kind: KindCreateTable, Verb: "CREATE UNLOGGED TABLE", Name: "t", Modifier: "UNLOGGED"}},
		{"CREATE TABLE IF NOT EXISTS t AS SELECT 1",
			Info{Kind: KindCreateTable, Verb: "CREATE TABLE", IfExists: true, Name: "t", NoColumnList: true}},
		{"CREATE TABLE IF NOT EXISTS t (id uuid, tags text[], n int ARRAY, s bigserial, serial varchar(255), \"Serial\" serial4, CONSTRAINT c CHECK (n > 0), PRIMARY KEY (id))",
			Info{Kind: KindCreateTable, Verb: "CREATE TABLE", IfExists: true, Name: "t",
				ArrayColumns: []string{"tags", "n"}, SerialColumns: []string{"s", `"Serial"`}}},
		{"CREATE TABLE t (amount numeric(10, 2) NOT NULL DEFAULT 0, at timestamp with time zone)",
			Info{Kind: KindCreateTable, Verb: "CREATE TABLE", Name: "t"}},

		// CREATE INDEX
		{"CREATE INDEX IF NOT EXISTS notes_created_at_idx ON notes (created_at)",
			Info{Kind: KindCreateIndex, Verb: "CREATE INDEX", IfExists: true, Name: "notes_created_at_idx", Table: "notes"}},
		{"CREATE UNIQUE INDEX IF NOT EXISTS u ON ONLY s.t (a, b)",
			Info{Kind: KindCreateIndex, Verb: "CREATE UNIQUE INDEX", IfExists: true, Unique: true, Name: "u", Table: "s.t"}},
		{"CREATE INDEX CONCURRENTLY i ON t (a)",
			Info{Kind: KindCreateIndex, Verb: "CREATE INDEX", Concurrently: true, Name: "i", Table: "t"}},
		{"CREATE INDEX ASYNC IF NOT EXISTS i ON t (a)",
			Info{Kind: KindCreateIndex, Verb: "CREATE INDEX", Async: true, IfExists: true, Name: "i", Table: "t"}},
		{"CREATE INDEX ON t (a)",
			Info{Kind: KindCreateIndex, Verb: "CREATE INDEX", Table: "t"}},

		// ALTER TABLE
		{"ALTER TABLE notes ADD COLUMN IF NOT EXISTS summary text",
			Info{Kind: KindAddColumn, Verb: "ALTER TABLE … ADD", IfExists: true, Name: "summary", Table: "notes"}},
		{"ALTER TABLE IF EXISTS ONLY notes ADD COLUMN IF NOT EXISTS n bigint NOT NULL DEFAULT 0",
			Info{Kind: KindAddColumn, Verb: "ALTER TABLE … ADD", IfExists: true, Name: "n", Table: "notes", NotNull: true, Default: true}},
		{"ALTER TABLE notes ADD COLUMN tags text[]",
			Info{Kind: KindAddColumn, Verb: "ALTER TABLE … ADD", Name: "tags", Table: "notes", ArrayColumns: []string{"tags"}}},
		{"ALTER TABLE notes ADD COLUMN IF NOT EXISTS a text, ADD COLUMN IF NOT EXISTS b text",
			Info{Kind: KindAddColumn, Verb: "ALTER TABLE … ADD", IfExists: true, Name: "a", Table: "notes", Multiple: true}},
		{"ALTER TABLE notes ADD summary text",
			Info{Kind: KindAddColumn, Verb: "ALTER TABLE … ADD", Name: "summary", Table: "notes", MissingColumnKeyword: true}},
		{"ALTER TABLE notes ADD CONSTRAINT c UNIQUE (title)",
			Info{Kind: KindOther, Verb: "ALTER TABLE … ADD", Table: "notes"}},
		{"ALTER TABLE notes ADD PRIMARY KEY (id)",
			Info{Kind: KindOther, Verb: "ALTER TABLE … ADD", Table: "notes"}},
		{"ALTER TABLE notes DROP COLUMN IF EXISTS summary",
			Info{Kind: KindDropColumn, Verb: "ALTER TABLE … DROP", IfExists: true, Name: "summary", Table: "notes"}},
		{"ALTER TABLE notes DROP COLUMN IF EXISTS a, DROP COLUMN IF EXISTS b",
			Info{Kind: KindDropColumn, Verb: "ALTER TABLE … DROP", IfExists: true, Name: "a", Table: "notes", Multiple: true}},
		{"ALTER TABLE notes DROP CONSTRAINT c",
			Info{Kind: KindOther, Verb: "ALTER TABLE … DROP", Table: "notes"}},
		{"ALTER TABLE notes ALTER COLUMN title TYPE text",
			Info{Kind: KindOther, Verb: "ALTER TABLE … ALTER", Table: "notes"}},
		{"ALTER TABLE notes RENAME TO n",
			Info{Kind: KindOther, Verb: "ALTER TABLE … RENAME", Table: "notes"}},

		// DROP
		{"DROP TABLE IF EXISTS notes",
			Info{Kind: KindDropTable, Verb: "DROP TABLE", IfExists: true, Name: "notes"}},
		{"DROP TABLE a, b",
			Info{Kind: KindDropTable, Verb: "DROP TABLE", Name: "a", Multiple: true}},
		{"DROP INDEX IF EXISTS s.i",
			Info{Kind: KindDropIndex, Verb: "DROP INDEX", IfExists: true, Name: "s.i"}},
		{"DROP INDEX CONCURRENTLY IF EXISTS i",
			Info{Kind: KindDropIndex, Verb: "DROP INDEX", IfExists: true, Name: "i", Concurrently: true}},

		// Other
		{"INSERT INTO notes VALUES (1)", Info{Verb: "INSERT"}},
		{"TRUNCATE notes", Info{Verb: "TRUNCATE"}},
		{"CREATE TRIGGER trg BEFORE INSERT ON notes EXECUTE FUNCTION f()", Info{Verb: "CREATE TRIGGER"}},
		{"CREATE OR REPLACE FUNCTION f() RETURNS int AS $$ CREATE TABLE x (id int); $$ LANGUAGE sql", Info{Verb: "CREATE OR REPLACE FUNCTION"}},
		{"CREATE EXTENSION IF NOT EXISTS pgcrypto", Info{Verb: "CREATE EXTENSION"}},
		{"CREATE TYPE mood AS ENUM ('a')", Info{Verb: "CREATE TYPE"}},
		{"CREATE TEMP VIEW v AS SELECT 1", Info{Verb: "CREATE TEMP VIEW"}},
		{"DROP TYPE mood", Info{Verb: "DROP TYPE"}},
		{"BEGIN", Info{Verb: "BEGIN"}},
		{`"create" TABLE t (id int)`, Info{}},
	}
	for _, tt := range tests {
		t.Run(tt.sql, func(t *testing.T) {
			got := Classify(one(t, tt.sql))
			got.indexAt = 0
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestRewriteAsync(t *testing.T) {
	tests := []struct {
		sql, want string
		ok        bool
	}{
		{"CREATE INDEX IF NOT EXISTS i ON t (a)", "CREATE INDEX ASYNC IF NOT EXISTS i ON t (a)", true},
		{"create unique index if not exists i on t (a, b)", "create unique index ASYNC if not exists i on t (a, b)", true},
		{"CREATE /* x */ INDEX\n  IF NOT EXISTS i ON t (a)", "CREATE /* x */ INDEX ASYNC\n  IF NOT EXISTS i ON t (a)", true},
		{"-- leading comment\nCREATE INDEX i ON t ((lower(a)))", "CREATE INDEX ASYNC i ON t ((lower(a)))", true},
		{"CREATE INDEX ASYNC i ON t (a)", "", false},
		{"CREATE TABLE \"index\" (id int)", "", false},
		{"SELECT 'CREATE INDEX i ON t (a)'", "", false},
		{"DROP INDEX IF EXISTS i", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.sql, func(t *testing.T) {
			got, ok := RewriteAsync(one(t, tt.sql))
			if ok != tt.ok || got != tt.want {
				t.Errorf("RewriteAsync = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestKindString(t *testing.T) {
	for k := KindOther; k <= KindDropIndex; k++ {
		if strings.TrimSpace(k.String()) == "" {
			t.Errorf("Kind(%d).String() is empty", k)
		}
	}
}
