// Package pgmigrate runs db/migrations with golang-migrate through its own
// database.Driver, the same one for local Postgres, Neon and Aurora DSQL.
// golang-migrate's stock postgres/pgx drivers do not work on DSQL: they
// lock with pg_advisory_lock and reset the version with TRUNCATE.
//
// The driver:
//
//   - locks with a row in schema_migrations_lock (owner, acquired_at,
//     heartbeat_at). A holder refreshes heartbeat_at every StaleAfter/4; a
//     lock whose heartbeat is older than StaleAfter is taken over.
//   - stores the version in schema_migrations, updated by DELETE + INSERT
//     in one transaction (DML only: DSQL cannot mix DDL and DML), and in the
//     same transaction the name and statement hash of each applied version
//     in schema_migrations_history, which Up checks against the embedded
//     files before running anything (history.go).
//   - runs every migration file as exactly one statement in its own
//     implicit transaction (one DDL per transaction on DSQL).
//   - retries its own statements and the migration statement on SQLSTATE
//     40001 (migrations are idempotent, see tools/lint/migrationlint).
//   - on DSQL only, rewrites CREATE [UNIQUE] INDEX to CREATE [UNIQUE] INDEX
//     ASYNC, waits for the job with sys.wait_for_job outside a transaction,
//     and drops the index again if the job fails.
//
// Use Runner (runner.go), not the driver directly.
package pgmigrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
	"github.com/bankai-tensei/go-keyway/internal/platform/sqlstmt"
)

// Table names. They are fixed so every environment looks the same.
const (
	versionTable = "schema_migrations"
	lockTable    = "schema_migrations_lock"
	// historyTable (history.go) is the third.
)

// Options configures a Runner.
type Options struct {
	// DSQL enables the Aurora DSQL behaviour (CREATE INDEX → ASYNC).
	DSQL bool
	// LockWait is how long to wait for another runner's lock (default 1m).
	LockWait time.Duration
	// StaleAfter is how old a lock's heartbeat must be before it is taken
	// over (default 2m). The holder refreshes it every StaleAfter/4.
	StaleAfter time.Duration
	// Retry bounds the 40001 retries (default pgretry.Default).
	Retry pgretry.Policy
	// Owner identifies this runner in the lock row (default
	// hostname/pid/random).
	Owner string
}

func (o Options) withDefaults() Options {
	if o.LockWait <= 0 {
		o.LockWait = time.Minute
	}
	if o.StaleAfter <= 0 {
		o.StaleAfter = 2 * time.Minute
	}
	if o.Retry.MaxAttempts == 0 {
		o.Retry = pgretry.Default
	}
	if o.Owner == "" {
		o.Owner = defaultOwner()
	}
	return o
}

// driver implements golang-migrate's database.Driver. golang-migrate's
// interface has no contexts, so the driver carries the context of the
// Runner call in progress (set by Runner before each call).
type driver struct {
	pool *pgxpool.Pool
	opts Options
	log  *slog.Logger

	mu  sync.Mutex
	ctx context.Context

	held *lockState // non-nil while this driver holds the lock (lock.go)

	// files is the identity of every embedded up migration (history.go).
	files map[uint]identity
	// forcing is set by Runner.Force around golang-migrate's Force, whose
	// SetVersion records every embedded version up to the forced one.
	forcing bool
}

var _ database.Driver = (*driver)(nil)

func newDriver(ctx context.Context, pool *pgxpool.Pool, opts Options, files map[uint]identity, log *slog.Logger) (*driver, error) {
	d := &driver{pool: pool, opts: opts, log: log, ctx: ctx, files: files}
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS ` + versionTable + ` (version bigint PRIMARY KEY, dirty boolean NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS ` + lockTable + ` (id integer PRIMARY KEY, owner text NOT NULL, acquired_at timestamptz NOT NULL, heartbeat_at timestamptz NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS ` + historyTable + ` (version bigint PRIMARY KEY, name text NOT NULL, statement_sha256 text NOT NULL, recorded_at timestamptz NOT NULL)`,
	} {
		if err := d.createIfNotExists(ctx, ddl); err != nil {
			return nil, fmt.Errorf("pgmigrate: create bookkeeping table: %w", err)
		}
	}
	return d, nil
}

// createIfNotExists runs a CREATE ... IF NOT EXISTS. On plain Postgres two
// sessions creating the same table at once both pass the IF NOT EXISTS
// check, and the loser fails on the catalog's unique indexes once the
// winner commits. Running the statement again then finds the table and
// does nothing.
func (d *driver) createIfNotExists(ctx context.Context, ddl string) error {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		err := d.exec(ctx, ddl)
		if err == nil || attempt == attempts || !isConcurrentCreate(err) {
			return err
		}
	}
}

// isConcurrentCreate reports whether err is what a CREATE ... IF NOT EXISTS
// that lost a race with an identical one raises: unique_violation (on
// pg_type_typname_nsp_index), duplicate_table or duplicate_object.
func isConcurrentCreate(err error) bool {
	pe, ok := errors.AsType[*pgconn.PgError](err)
	return ok && (pe.Code == "23505" || pe.Code == "42P07" || pe.Code == "42710")
}

func (d *driver) setContext(ctx context.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ctx = ctx
}

func (d *driver) context() context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ctx
}

// exec runs one statement in its own implicit transaction, retrying 40001.
// Without arguments pgx uses the simple protocol.
func (d *driver) exec(ctx context.Context, sql string, args ...any) error {
	return pgretry.Do(ctx, d.opts.Retry, func(int) error {
		_, err := d.pool.Exec(ctx, sql, args...)
		return err
	})
}

// Open is required by database.Driver; use pgmigrate.New instead.
func (d *driver) Open(string) (database.Driver, error) {
	return nil, errors.New("pgmigrate: Open is not supported; use pgmigrate.New")
}

// Close stops the lock heartbeat. The pool belongs to the caller.
func (d *driver) Close() error {
	_ = d.stopHeartbeat() // a lost lock was reported by the call that held it
	return nil
}

// Drop is not supported: migrations never drop the whole database.
func (d *driver) Drop() error {
	return errors.New("pgmigrate: Drop is not supported")
}

// Version returns the current version, or database.NilVersion.
func (d *driver) Version() (int, bool, error) {
	ctx := d.context()
	var (
		version int64
		dirty   bool
	)
	err := pgretry.Do(ctx, d.opts.Retry, func(int) error {
		return d.pool.QueryRow(ctx, `SELECT version, dirty FROM `+versionTable+` LIMIT 1`).Scan(&version, &dirty)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return database.NilVersion, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("pgmigrate: read version: %w", err)
	}
	return int(version), dirty, nil
}

// SetVersion replaces the version row: DELETE + INSERT in one transaction,
// retried as a whole on 40001. The same transaction updates the history
// (writeVersionHistory). The transaction first refreshes this
// runner's lock row and rolls back unless it still owns it, so a version
// is recorded only while the lock is held (a concurrent takeover writes
// the same row, so one of the two transactions fails with 40001 and sees
// the other's result when it is retried).
func (d *driver) SetVersion(version int, dirty bool) error {
	ctx := d.workContext()
	if err := lost(ctx); err != nil {
		return err
	}
	var lostErr error
	err := pgretry.Do(ctx, d.opts.Retry, func(int) error {
		return pgx.BeginTxFunc(ctx, d.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
			held, err := d.refreshLock(ctx, tx)
			if err != nil {
				return err
			}
			if !held {
				lostErr = d.lostError(fmt.Sprintf("found when recording version %d (dirty=%v), which was not recorded", version, dirty))
				return lostErr
			}
			if _, err := tx.Exec(ctx, `DELETE FROM `+versionTable); err != nil {
				return err
			}
			// Same rule as golang-migrate's own drivers: NilVersion is only
			// stored when it is dirty.
			if version >= 0 || (version == database.NilVersion && dirty) {
				if _, err := tx.Exec(ctx, `INSERT INTO `+versionTable+` (version, dirty) VALUES ($1, $2)`, int64(version), dirty); err != nil {
					return err
				}
			}
			return d.writeVersionHistory(ctx, tx, version, dirty, d.isForcing())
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
		return fmt.Errorf("pgmigrate: set version %d (dirty=%v): %w", version, dirty, err)
	}
	return nil
}

// Run executes one migration file. It must hold exactly one statement.
func (d *driver) Run(migration io.Reader) error {
	ctx := d.workContext()
	if err := d.ensureHeld(ctx); err != nil {
		return err
	}
	if err := d.run(ctx, migration); err != nil {
		if lerr := lost(ctx); lerr != nil {
			return lerr // the heartbeat cancelled the statement
		}
		return err
	}
	return nil
}

func (d *driver) run(ctx context.Context, migration io.Reader) error {
	body, err := io.ReadAll(migration)
	if err != nil {
		return fmt.Errorf("pgmigrate: read migration: %w", err)
	}
	stmts, err := sqlstmt.Split(string(body))
	if err != nil {
		return fmt.Errorf("pgmigrate: %w", err)
	}
	if len(stmts) != 1 {
		return fmt.Errorf("pgmigrate: a migration file must contain exactly one statement, found %d (run `go run ./tools/lint/migrationlint db/migrations`)", len(stmts))
	}
	stmt := stmts[0]
	if d.opts.DSQL {
		if async, ok := sqlstmt.RewriteAsync(stmt); ok {
			return buildIndexAsync(ctx, dsqlIndexer{d}, async, sqlstmt.Classify(stmt).Name, d.log, defaultAsyncWait)
		}
	}
	if err := d.exec(ctx, stmt.Text); err != nil {
		return fmt.Errorf("pgmigrate: %w", err)
	}
	return nil
}

func (d *driver) setForcing(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.forcing = on
}

func (d *driver) isForcing() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.forcing
}
