// Command migrationlint checks db/migrations against the Aurora DSQL
// migration rules (docs/agents/postgres.md 「Aurora DSQL のルール」). It runs in `make lint`:
//
//	go run ./tools/lint/migrationlint db/migrations
//
// Rules:
//
//   - File names are NNNNNN_name.up.sql / NNNNNN_name.down.sql: six-digit
//     versions numbered 000001, 000002, ... with no gaps or duplicates, and
//     an up and a down file with the same name for every version.
//   - Every file holds exactly one statement.
//   - Allow-list: CREATE TABLE, CREATE [UNIQUE] INDEX, ALTER TABLE … ADD
//     COLUMN, ALTER TABLE … DROP COLUMN, DROP TABLE, DROP INDEX. Everything
//     else (DML, TRUNCATE, triggers, extensions, CREATE TYPE, ...) is
//     rejected.
//   - IF NOT EXISTS / IF EXISTS is required, so a failed run can be re-run.
//   - No CONCURRENTLY, no hand-written ASYNC, no temporary/unlogged tables,
//     no array or serial column types, no NOT NULL or DEFAULT on ADD COLUMN.
//   - ADD COLUMN takes a name and a type only: no PRIMARY KEY, UNIQUE,
//     REFERENCES, CHECK or GENERATED on it. No CREATE INDEX … USING other
//     than btree (gin, gist, hash, ...), no CREATE TABLE … PARTITION BY.
//
// Statements are split and classified by internal/platform/sqlstmt, the
// same code the migration driver uses to rewrite CREATE INDEX for DSQL.
package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/bankai-tensei/go-keyway/internal/platform/sqlstmt"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tools/lint/migrationlint <migrations-dir>")
		os.Exit(2)
	}
	dir := os.Args[1]
	problems, err := lintDir(os.DirFS(dir))
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrationlint: %v\n", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p.format(dir))
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "migrationlint: %d problem(s). Rules: docs/agents/postgres.md 「Aurora DSQL のルール」「マイグレーション」.\n", len(problems))
		os.Exit(1)
	}
}

// problem is one finding. line is 0 for file-level findings.
type problem struct {
	file string
	line int
	msg  string
}

func (p problem) format(dir string) string {
	name := path.Join(dir, p.file)
	if p.line > 0 {
		return fmt.Sprintf("%s:%d: %s", name, p.line, p.msg)
	}
	return fmt.Sprintf("%s: %s", name, p.msg)
}

var fileRE = regexp.MustCompile(`^([0-9]{6})_([a-z0-9]+(?:_[a-z0-9]+)*)\.(up|down)\.sql$`)

// ignored are files that may live in the directory besides migrations.
var ignored = map[string]bool{".gitkeep": true}

// lintDir checks every file at the root of fsys.
func lintDir(fsys fs.FS) ([]problem, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var (
		problems []problem
		files    = map[string]string{} // name → content
	)
	for _, e := range entries {
		if ignored[e.Name()] {
			continue
		}
		if e.IsDir() {
			problems = append(problems, problem{file: e.Name(), msg: "unexpected directory: migrations live directly in db/migrations"})
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, err
		}
		files[e.Name()] = string(b)
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	problems = append(problems, lintNames(names)...)
	for _, n := range names {
		if fileRE.MatchString(n) {
			problems = append(problems, lintFile(n, files[n])...)
		}
	}
	return problems, nil
}

// lintNames checks file naming, numbering and up/down pairing.
func lintNames(names []string) []problem {
	var problems []problem
	type pair struct{ up, down []string }
	byVersion := map[int]*pair{}
	for _, n := range names {
		m := fileRE.FindStringSubmatch(n)
		if m == nil {
			problems = append(problems, problem{file: n, msg: "file name must be NNNNNN_name.up.sql or NNNNNN_name.down.sql " +
				"(six-digit version, lower_snake_case name), e.g. 000002_add_notes_summary.up.sql"})
			continue
		}
		v, _ := strconv.Atoi(m[1])
		p := byVersion[v]
		if p == nil {
			p = &pair{}
			byVersion[v] = p
		}
		if m[3] == "up" {
			p.up = append(p.up, n)
		} else {
			p.down = append(p.down, n)
		}
	}
	versions := make([]int, 0, len(byVersion))
	for v := range byVersion {
		versions = append(versions, v)
	}
	slices.Sort(versions)
	for i, v := range versions {
		p := byVersion[v]
		first := firstOf(p.up, p.down)
		if want := i + 1; v != want {
			problems = append(problems, problem{file: first, msg: fmt.Sprintf(
				"version %06d is out of sequence: expected %06d. Versions are 000001, 000002, ... with no gaps; "+
					"renumber this migration to the next free version (if another branch added the same number, take the next one after rebasing)", v, want)})
		}
		switch {
		case len(p.up) > 1 || len(p.down) > 1:
			problems = append(problems, problem{file: first, msg: fmt.Sprintf(
				"version %06d is used by more than one migration (%s); give each migration its own version: renumber yours to the next free version",
				v, strings.Join(append(append([]string{}, p.up...), p.down...), ", "))})
		case len(p.up) == 0:
			problems = append(problems, problem{file: first, msg: fmt.Sprintf(
				"missing %s: every migration needs an up and a down file with the same name", strings.Replace(p.down[0], ".down.sql", ".up.sql", 1))})
		case len(p.down) == 0:
			problems = append(problems, problem{file: first, msg: fmt.Sprintf(
				"missing %s: every migration needs an up and a down file with the same name", strings.Replace(p.up[0], ".up.sql", ".down.sql", 1))})
		case strings.TrimSuffix(p.up[0], ".up.sql") != strings.TrimSuffix(p.down[0], ".down.sql"):
			problems = append(problems, problem{file: first, msg: fmt.Sprintf(
				"%s and %s have different names; the up and down files of a version must share the name", p.up[0], p.down[0])})
		}
	}
	return problems
}

func firstOf(a, b []string) string {
	if len(a) > 0 {
		return a[0]
	}
	return b[0]
}

const allowed = "Allowed statements: CREATE TABLE IF NOT EXISTS, CREATE [UNIQUE] INDEX IF NOT EXISTS, " +
	"ALTER TABLE … ADD COLUMN IF NOT EXISTS, ALTER TABLE … DROP COLUMN IF EXISTS, DROP TABLE IF EXISTS, DROP INDEX IF EXISTS."

// lintFile checks the content of one migration file.
func lintFile(name, content string) []problem {
	stmts, err := sqlstmt.Split(content)
	if err != nil {
		return []problem{{file: name, msg: fmt.Sprintf("cannot be split into statements: %v", err)}}
	}
	switch len(stmts) {
	case 0:
		return []problem{{file: name, msg: "is empty: write exactly one statement. " + allowed}}
	case 1:
	default:
		return []problem{{file: name, line: stmts[1].Line, msg: fmt.Sprintf(
			"has %d statements: write exactly one statement per file (Aurora DSQL runs one DDL statement per transaction). "+
				"Split it into consecutive migrations, one statement each", len(stmts))}}
	}
	s := stmts[0]
	var msgs []string
	add := func(format string, args ...any) { msgs = append(msgs, fmt.Sprintf(format, args...)) }
	info := sqlstmt.Classify(s)

	switch info.Kind {
	case sqlstmt.KindOther:
		add("%s", otherMessage(info.Verb))
	case sqlstmt.KindCreateTable:
		if info.Modifier != "" {
			add("CREATE %s TABLE is not allowed (Aurora DSQL has no temporary or unlogged tables): write CREATE TABLE IF NOT EXISTS", info.Modifier)
		}
		if info.NoColumnList {
			add("CREATE TABLE without a column list (… AS SELECT, … PARTITION OF, … OF type) is not allowed: list the columns, CREATE TABLE IF NOT EXISTS t (id uuid PRIMARY KEY, ...); copy data outside migrations")
		}
		if info.PartitionBy {
			add("CREATE TABLE … PARTITION BY is not supported by Aurora DSQL (no partitioned tables): create a plain table; DSQL distributes rows by primary key itself")
		}
		if !info.IfExists {
			add("write CREATE TABLE IF NOT EXISTS %s so a failed run can be re-run", orName(info.Name, "<table>"))
		}
	case sqlstmt.KindCreateIndex:
		if info.Async {
			add("do not write ASYNC: write plain CREATE INDEX; the migration driver adds ASYNC itself on Aurora DSQL (plain Postgres rejects ASYNC)")
		}
		if info.Concurrently {
			add("CONCURRENTLY is not allowed: remove it (Aurora DSQL builds indexes asynchronously; the driver rewrites CREATE INDEX to CREATE INDEX ASYNC there)")
		}
		if info.IndexMethod != "" && info.IndexMethod != "btree" {
			add("CREATE INDEX … USING %s is not supported by Aurora DSQL (btree indexes only): drop USING %s; for search over documents keep a derived table or use another store", info.IndexMethod, info.IndexMethod)
		}
		if info.Name == "" {
			add("name the index:CREATE INDEX IF NOT EXISTS <table>_<columns>_idx ON <table> (...)")
		} else if !info.IfExists {
			add("write CREATE %sINDEX IF NOT EXISTS %s so a failed run can be re-run", unique(info.Unique), info.Name)
		}
	case sqlstmt.KindAddColumn:
		if info.MissingColumnKeyword {
			add("write ADD COLUMN explicitly: ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s <type>", orName(info.Table, "<table>"), orName(info.Name, "<column>"))
		} else if !info.IfExists {
			add("write ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s so a failed run can be re-run", orName(info.Table, "<table>"), orName(info.Name, "<column>"))
		}
		if info.NotNull {
			add("ADD COLUMN … NOT NULL is not supported by Aurora DSQL: add the column as nullable and enforce presence in the service layer")
		}
		if info.Default {
			add("ADD COLUMN … DEFAULT is not supported by Aurora DSQL: add the column without a default and set the value in the service layer (backfill old rows outside migrations)")
		}
		for _, c := range slices.Compact(slices.Clone(info.ColumnConstraints)) {
			add("ADD COLUMN … %s is not supported by Aurora DSQL (ADD COLUMN takes a name and a type only): %s", c, addColumnConstraintFix(c))
		}
	case sqlstmt.KindDropColumn:
		if info.MissingColumnKeyword {
			add("write DROP COLUMN explicitly: ALTER TABLE %s DROP COLUMN IF EXISTS %s", orName(info.Table, "<table>"), orName(info.Name, "<column>"))
		} else if !info.IfExists {
			add("write ALTER TABLE %s DROP COLUMN IF EXISTS %s so a failed run can be re-run", orName(info.Table, "<table>"), orName(info.Name, "<column>"))
		}
	case sqlstmt.KindDropTable:
		if !info.IfExists {
			add("write DROP TABLE IF EXISTS %s so a failed run can be re-run", orName(info.Name, "<table>"))
		}
	case sqlstmt.KindDropIndex:
		if info.Concurrently {
			add("CONCURRENTLY is not allowed: write DROP INDEX IF EXISTS %s", orName(info.Name, "<index>"))
		} else if !info.IfExists {
			add("write DROP INDEX IF EXISTS %s so a failed run can be re-run", orName(info.Name, "<index>"))
		}
	}
	if info.Multiple {
		add("does more than one thing in one statement (several ALTER TABLE actions or several dropped objects): write one migration per column/object")
	}
	for _, c := range info.ArrayColumns {
		add("column %s has an array type, which Aurora DSQL does not support: use a separate table with one row per element, or a jsonb column", c)
	}
	for _, c := range info.SerialColumns {
		add("column %s is serial, which needs a sequence default: use uuid PRIMARY KEY with IDs generated by the application (uuid.NewV7())", c)
	}

	problems := make([]problem, 0, len(msgs))
	for _, m := range msgs {
		problems = append(problems, problem{file: name, line: s.Line, msg: m})
	}
	return problems
}

// addColumnConstraintFix says what to do instead of a constraint on an
// added column.
func addColumnConstraintFix(c string) string {
	switch c {
	case "UNIQUE":
		return "add the column, then a separate migration CREATE UNIQUE INDEX IF NOT EXISTS <table>_<column>_key ON <table> (<column>)"
	case "PRIMARY KEY":
		return "a table's primary key is fixed at CREATE TABLE; create a new table if it must change"
	case "REFERENCES":
		return "Aurora DSQL has no foreign keys; check that the referenced row exists in the service layer"
	case "GENERATED":
		return "compute the value in the service layer and store it in a plain column"
	default: // CHECK
		return "validate the value in the service layer"
	}
}

// otherMessage explains why a statement outside the allow-list is rejected
// and what to do instead.
func otherMessage(verb string) string {
	first, _, _ := strings.Cut(verb, " ")
	switch {
	case verb == "":
		return "is not a recognized statement. " + allowed
	case slices.Contains([]string{"INSERT", "UPDATE", "DELETE", "MERGE", "COPY", "SELECT", "WITH", "VALUES"}, first):
		return fmt.Sprintf("%s is not allowed: migrations change the schema only, never data (Aurora DSQL cannot mix DDL and DML in one transaction). "+
			"Do data changes in application code or a one-off job. %s", first, allowed)
	case first == "TRUNCATE":
		return "TRUNCATE is not supported by Aurora DSQL and migrations must not touch data: remove it (to empty a table, delete rows in batches of at most 3,000 outside migrations). " + allowed
	case first == "BEGIN" || first == "COMMIT" || first == "START" || first == "ROLLBACK" || first == "END":
		return fmt.Sprintf("%s is not allowed: each migration file is one statement and runs in its own transaction; remove transaction control", first)
	case strings.HasPrefix(verb, "ALTER TABLE … ALTER"):
		return "ALTER TABLE … ALTER COLUMN is not allowed (Aurora DSQL cannot change column types, SET NOT NULL or defaults): " +
			"add a new column (ADD COLUMN IF NOT EXISTS), move the data outside migrations, then drop the old column"
	case strings.HasPrefix(verb, "ALTER TABLE … ADD"):
		return "only ADD COLUMN is allowed in ALTER TABLE (no ADD CONSTRAINT / PRIMARY KEY / UNIQUE / FOREIGN KEY): " +
			"declare constraints in CREATE TABLE, or use CREATE UNIQUE INDEX IF NOT EXISTS for uniqueness"
	case strings.HasPrefix(verb, "ALTER TABLE"):
		return fmt.Sprintf("%s is not allowed: the only ALTER TABLE forms are ADD COLUMN IF NOT EXISTS and DROP COLUMN IF EXISTS. "+
			"To rename, add the new column, move the data outside migrations, and drop the old one", verb)
	case strings.Contains(verb, "TRIGGER"), strings.Contains(verb, "FUNCTION"), strings.Contains(verb, "PROCEDURE"), strings.Contains(verb, "RULE"):
		return fmt.Sprintf("%s is not allowed (Aurora DSQL has no triggers; keep logic in the service layer). %s", verb, allowed)
	case strings.Contains(verb, "EXTENSION"):
		return fmt.Sprintf("%s is not allowed: Aurora DSQL does not support extensions. %s", verb, allowed)
	case strings.Contains(verb, "TYPE") || strings.Contains(verb, "DOMAIN"):
		return fmt.Sprintf("%s is not allowed: Aurora DSQL does not support CREATE TYPE; use varchar/text with validation in the service layer. %s", verb, allowed)
	case strings.Contains(verb, "SEQUENCE"):
		return fmt.Sprintf("%s is not allowed: use uuid primary keys generated by the application (uuid.NewV7()). %s", verb, allowed)
	case strings.Contains(verb, "TEMP"):
		return fmt.Sprintf("%s is not allowed: Aurora DSQL has no temporary objects. %s", verb, allowed)
	default:
		return fmt.Sprintf("%s is not allowed in migrations. %s", verb, allowed)
	}
}

func orName(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func unique(u bool) string {
	if u {
		return "UNIQUE "
	}
	return ""
}
