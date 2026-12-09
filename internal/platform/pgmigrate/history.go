package pgmigrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strings"

	"github.com/golang-migrate/migrate/v4/source"
	"github.com/jackc/pgx/v5"

	"github.com/bankai-tensei/go-keyway/internal/platform/sqlstmt"
)

// The migration history: which migration each applied version was.
//
// schema_migrations holds only a version number, so a database migrated by
// another app (or another checkout with different migrations) looks just
// like this app's: version 3 is version 3. golang-migrate then skips this
// app's 000001–000003 and runs 000004 on a schema it was not written for.
// schema_migrations_history records, for every version applied, the
// migration's name and a hash of its statement, and Up refuses to run when
// a recorded version does not match the embedded file of that version
// (ErrHistoryMismatch), before running anything.
//
//   - Recorded: when a version is set clean (after its migration ran, in the
//     same transaction as the version, so the two never disagree), and by
//     Force, which records every embedded version up to the forced one (the
//     operator asserts the schema matches the files).
//   - Forgotten: rows above the version being set (Force to a lower version).
//   - The hash is of the statement with comments removed and whitespace and
//     keyword case normalized, so editing a comment is not a change.
//   - Databases migrated before the history existed have no rows. The first
//     Up records the embedded identity of every version already applied
//     (backfill, logged as a warning): the history cannot know what ran
//     before, so it accepts the current files, as the version alone did,
//     after one plausibility check (checkLegacySchema): the tables and
//     indexes those files leave behind must exist. From then on any
//     difference is caught. A version with no row (only possible for a gap
//     in the files) is accepted as unknown.
//   - Versions newer than the newest embedded file (an older build, see
//     Runner.prepare) are not checked: this build does not know them.
//
// All of it is DML on a table created like the other bookkeeping tables
// (idempotent DDL in its own transaction), so it follows the Aurora DSQL
// rules.

// historyTable records the identity of each applied migration.
const historyTable = "schema_migrations_history"

// ErrHistoryMismatch means the database's applied migrations are not the
// embedded ones: it was migrated by another app or another checkout, or an
// applied migration file was changed afterwards. Match it with errors.Is.
var ErrHistoryMismatch = errors.New("the database's migration history does not match db/migrations")

// identity is what a migration file is: its name and statement hash.
type identity struct {
	Name string
	Hash string
	// stmt is the file's statement when it holds exactly one (embedded
	// files only; used by checkLegacySchema).
	stmt *sqlstmt.Info
}

func (i identity) String() string {
	return fmt.Sprintf("%s (statement sha256 %.12s)", i.Name, i.Hash)
}

// historyRow is one recorded version.
type historyRow struct {
	Version uint
	identity
}

// fileIdentities reads the identity of every up migration in src, by
// version.
func fileIdentities(src source.Driver) (map[uint]identity, error) {
	files := map[uint]identity{}
	v, err := src.First()
	for err == nil {
		body, name, rerr := src.ReadUp(v)
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return nil, fmt.Errorf("pgmigrate: read migration %06d: %w", v, rerr)
		}
		if rerr == nil {
			b, rerr := io.ReadAll(body)
			_ = body.Close()
			if rerr != nil {
				return nil, fmt.Errorf("pgmigrate: read migration %06d: %w", v, rerr)
			}
			id := identity{Name: fmt.Sprintf("%06d_%s", v, name), Hash: statementHash(b)}
			if stmts, err := sqlstmt.Split(string(b)); err == nil && len(stmts) == 1 {
				info := sqlstmt.Classify(stmts[0])
				id.stmt = &info
			}
			files[v] = id
		}
		v, err = src.Next(v)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("pgmigrate: read migrations: %w", err)
	}
	return files, nil
}

// statementHash hashes the statement of a migration file with comments
// removed, whitespace collapsed and unquoted words lower-cased. A file
// that does not lex is hashed as written (it fails when run anyway).
func statementHash(body []byte) string {
	stmts, err := sqlstmt.Split(string(body))
	canon := string(body)
	if err == nil {
		var parts []string
		for i, s := range stmts {
			if i > 0 {
				parts = append(parts, ";")
			}
			for _, t := range s.Tokens {
				if t.Kind == sqlstmt.Word {
					parts = append(parts, t.Value)
				} else {
					parts = append(parts, t.Text)
				}
			}
		}
		canon = strings.Join(parts, " ")
	}
	sum := sha256.Sum256([]byte(canon))
	return hex.EncodeToString(sum[:])
}

// checkHistory compares the recorded rows with the embedded files. Rows
// above newest (the newest embedded version) are not checked.
func checkHistory(rows []historyRow, files map[uint]identity, newest uint) error {
	var problems []string
	for _, row := range rows {
		if row.Version > newest {
			continue
		}
		file, ok := files[row.Version]
		switch {
		case !ok:
			problems = append(problems, fmt.Sprintf("version %d was applied as %s, but db/migrations has no migration %06d", row.Version, row.identity, row.Version))
		case file.Name != row.Name:
			problems = append(problems, fmt.Sprintf("version %d was applied as %s, but db/migrations has %s", row.Version, row.identity, file))
		case file.Hash != row.Hash:
			problems = append(problems, fmt.Sprintf("version %d (%s) was applied with a different statement (sha256 %.12s) than the file now has (sha256 %.12s): the file was edited after it was applied",
				row.Version, row.Name, row.Hash, file.Hash))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	const shown = 5
	more := ""
	if len(problems) > shown {
		more = fmt.Sprintf("; and %d more", len(problems)-shown)
		problems = problems[:shown]
	}
	return fmt.Errorf("%w: %s%s. Nothing was run. If this database belongs to another app or another checkout, point this one at its own database "+
		"(locally: this checkout's .env, COMPOSE_PROJECT_NAME and ports; AGENTS.md 「ローカルで安全に動かす」). If you changed an applied migration on purpose, "+
		"make sure the schema matches the files and run `migrate force <current version>` to record them as applied",
		ErrHistoryMismatch, strings.Join(problems, "; "), more)
}

// readHistory returns the recorded rows, by version.
func (d *driver) readHistory(ctx context.Context) ([]historyRow, error) {
	var rows []historyRow
	err := d.retry(ctx, func() error {
		rows = rows[:0]
		res, err := d.pool.Query(ctx, `SELECT version, name, statement_sha256 FROM `+historyTable+` ORDER BY version`)
		if err != nil {
			return err
		}
		var (
			v    int64
			name string
			hash string
		)
		_, err = pgx.ForEachRow(res, []any{&v, &name, &hash}, func() error {
			rows = append(rows, historyRow{Version: uint(v), identity: identity{Name: name, Hash: hash}})
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("pgmigrate: read %s: %w", historyTable, err)
	}
	return rows, nil
}

// verifyHistory runs under the lock before anything is applied: it fails
// with ErrHistoryMismatch when the recorded history does not match the
// files, and backfills a database that has none (see the top of this
// file). v and dirty are the current version.
func (d *driver) verifyHistory(ctx context.Context, v int, dirty bool, newest uint) error {
	rows, err := d.readHistory(ctx)
	if err != nil {
		return err
	}
	if len(rows) > 0 || v < 0 {
		return checkHistory(rows, d.files, newest)
	}
	var backfill []uint
	for ver := range d.files {
		if ver < uint(v) || (ver == uint(v) && !dirty) {
			backfill = append(backfill, ver)
		}
	}
	if len(backfill) == 0 {
		return nil
	}
	slices.Sort(backfill)
	if err := d.checkLegacySchema(ctx, v, backfill); err != nil {
		return err
	}
	if err := d.writeHistory(ctx, "record the history of migrations applied before it was kept", func(tx pgx.Tx) error {
		for _, ver := range backfill {
			if err := d.recordVersion(ctx, tx, ver, false); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	d.log.WarnContext(ctx, "recorded the identity of the migrations applied before pgmigrate kept a history: "+
		"the current files are taken as what ran; from now on a database whose migrations differ from db/migrations is refused",
		slog.Int("versions", len(backfill)), slog.Uint64("first", uint64(backfill[0])), slog.Uint64("last", uint64(backfill[len(backfill)-1])))
	return nil
}

// writeHistory runs fn in a transaction that commits only while this
// runner holds the lock (like SetVersion), retried as a whole on 40001.
func (d *driver) writeHistory(ctx context.Context, what string, fn func(pgx.Tx) error) error {
	if err := lost(ctx); err != nil {
		return err
	}
	var lostErr error
	err := d.retry(ctx, func() error {
		return pgx.BeginTxFunc(ctx, d.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			held, err := d.refreshLock(ctx, tx)
			if err != nil {
				return err
			}
			if !held {
				lostErr = d.lostError("found when trying to " + what + ", which was not done")
				return lostErr
			}
			return fn(tx)
		})
	})
	if lostErr != nil {
		d.markLost(lostErr)
		return lostErr
	}
	if lerr := lost(ctx); err != nil && lerr != nil {
		return lerr
	}
	if err != nil {
		return fmt.Errorf("pgmigrate: %s: %w", what, err)
	}
	return nil
}

// recordVersion writes the embedded identity of version ver. replace
// overwrites a recorded one (Force); otherwise a recorded identity is kept
// (it was checked before anything ran). A version with no file is skipped.
func (d *driver) recordVersion(ctx context.Context, tx pgx.Tx, ver uint, replace bool) error {
	id, ok := d.files[ver]
	if !ok {
		return nil
	}
	conflict := `DO NOTHING`
	if replace {
		conflict = `DO UPDATE SET name = excluded.name, statement_sha256 = excluded.statement_sha256, recorded_at = excluded.recorded_at`
	}
	_, err := tx.Exec(ctx, `INSERT INTO `+historyTable+` (version, name, statement_sha256, recorded_at) VALUES ($1, $2, $3, now()) ON CONFLICT (version) `+conflict,
		int64(ver), id.Name, id.Hash)
	return err
}

// writeVersionHistory updates the history in SetVersion's transaction:
// rows above version are forgotten; a clean version is recorded, and with
// forcing every embedded version up to it is (re)recorded.
func (d *driver) writeVersionHistory(ctx context.Context, tx pgx.Tx, version int, dirty, forcing bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+historyTable+` WHERE version > $1`, int64(version)); err != nil {
		return err
	}
	if dirty || version < 0 {
		return nil
	}
	if !forcing {
		return d.recordVersion(ctx, tx, uint(version), false)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM `+historyTable+` WHERE version <= $1`, int64(version)); err != nil {
		return err
	}
	vers := make([]uint, 0, len(d.files))
	for ver := range d.files {
		if ver <= uint(version) {
			vers = append(vers, ver)
		}
	}
	slices.Sort(vers)
	for _, ver := range vers {
		if err := d.recordVersion(ctx, tx, ver, true); err != nil {
			return err
		}
	}
	return nil
}

// checkLegacySchema runs before a backfill: the database is at version v
// with no history, and the backfilled files must plausibly be what ran.
// Every table and index they create and do not drop again has to exist;
// otherwise the database was migrated by another app (ErrHistoryMismatch)
// and nothing is recorded or run. If the lookup itself fails (to_regclass
// on Aurora DSQL is UNVERIFIED), the check is skipped with a warning
// rather than blocking a deploy.
func (d *driver) checkLegacySchema(ctx context.Context, v int, versions []uint) error {
	type object struct{ kind, name, table string }
	var expected []object
	drop := func(match func(object) bool) {
		expected = slices.DeleteFunc(expected, match)
	}
	for _, ver := range versions {
		st := d.files[ver].stmt
		if st == nil || st.Multiple {
			continue
		}
		switch st.Kind {
		case sqlstmt.KindCreateTable:
			if st.Name != "" {
				expected = append(expected, object{"table", st.Name, st.Name})
			}
		case sqlstmt.KindCreateIndex:
			if st.Name != "" {
				expected = append(expected, object{"index", st.Name, st.Table})
			}
		case sqlstmt.KindDropTable:
			drop(func(o object) bool { return o.table == st.Name })
		case sqlstmt.KindDropIndex:
			drop(func(o object) bool { return o.kind == "index" && o.name == st.Name })
		case sqlstmt.KindAddColumn, sqlstmt.KindDropColumn, sqlstmt.KindOther:
			// Columns are not checked: tables and indexes tell apps apart.
		}
	}
	var missing []string
	for _, o := range expected {
		var ok bool
		err := d.retry(ctx, func() error {
			return d.pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, o.name).Scan(&ok)
		})
		if err != nil {
			d.log.WarnContext(ctx, "could not check that the schema matches db/migrations before recording its history; recording it anyway",
				slog.Any("error", err))
			return nil
		}
		if !ok {
			missing = append(missing, o.kind+" "+o.name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: the database is at version %d with no recorded history, and %s, which db/migrations up to version %d creates, does not exist. "+
		"Nothing was run or recorded. The database was migrated by another app or another checkout: point this one at its own database "+
		"(locally: this checkout's .env, COMPOSE_PROJECT_NAME and ports; AGENTS.md 「ローカルで安全に動かす」)",
		ErrHistoryMismatch, v, strings.Join(missing, ", "), v)
}
