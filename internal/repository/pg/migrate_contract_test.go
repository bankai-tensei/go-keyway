//go:build contract

package pg

// Tests of internal/platform/pgmigrate against compose Postgres. They live
// here because `make test-contract` runs ./internal/repository/... (and the
// service-level tests in ./internal/app/...), not ./internal/platform/....
// Each test migrates its own throwaway database (pgmigrate_test_<random>,
// created from and dropped through the contract-test database), so they
// touch neither the dev database nor the tables of the CRUD tests.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgmigrate"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgpool"
)

// freshDatabase creates an empty database for one test and returns a
// migration pool connected to it.
func freshDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testCfg.Dialect != config.DialectPostgres {
		t.Skip("needs CREATE DATABASE (plain Postgres only)")
	}
	ctx := t.Context()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "pgmigrate_test_" + hex.EncodeToString(b)
	if _, err := testPool.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(testCfg.MigrateURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	cfg := testCfg
	cfg.MigrateURL = u.String()
	pool, err := pgpool.NewForMigrations(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = testPool.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	})
	return pool
}

// logBuffer collects log output for assertions.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func newRunner(t *testing.T, pool *pgxpool.Pool, files fstest.MapFS, opts pgmigrate.Options) (*pgmigrate.Runner, *logBuffer) {
	t.Helper()
	logs := &logBuffer{}
	r, err := pgmigrate.New(t.Context(), pool, files, opts, slog.New(slog.NewTextHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, logs
}

func migrations(kv ...string) fstest.MapFS {
	fs := fstest.MapFS{".gitkeep": {}}
	for i := 0; i < len(kv); i += 2 {
		fs[kv[i]] = &fstest.MapFile{Data: []byte(kv[i+1])}
	}
	return fs
}

var twoMigrations = migrations(
	"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY, name varchar(255) NOT NULL);",
	"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
	"000002_add_things_name_idx.up.sql", "-- an index\nCREATE INDEX IF NOT EXISTS things_name_idx ON things (name);",
	"000002_add_things_name_idx.down.sql", "DROP INDEX IF EXISTS things_name_idx;",
)

func wantStatus(t *testing.T, r *pgmigrate.Runner, want pgmigrate.Status) {
	t.Helper()
	got, err := r.Version(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("status = %s, want %s", got, want)
	}
}

func exists(t *testing.T, pool *pgxpool.Pool, relation string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass($1) IS NOT NULL`, relation).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestMigrateUpFreshThenNoop(t *testing.T) {
	pool := freshDatabase(t)
	r, logs := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	wantStatus(t, r, pgmigrate.Status{})

	if err := r.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
	if !exists(t, pool, "things") || !exists(t, pool, "things_name_idx") {
		t.Fatal("migrations did not create the table and the index")
	}

	if err := r.Up(t.Context()); err != nil {
		t.Fatalf("second Up = %v, want nil (no-op)", err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
	if !strings.Contains(logs.String(), "migrations are up to date") {
		t.Errorf("second Up did not log a no-op:\n%s", logs)
	}
}

func TestMigrateNoMigrations(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, migrations(), pgmigrate.Options{})
	if err := r.Up(t.Context()); err != nil {
		t.Fatalf("Up with no migrations = %v, want nil", err)
	}
	wantStatus(t, r, pgmigrate.Status{})
}

func TestMigrateDirtyRecovery(t *testing.T) {
	pool := freshDatabase(t)
	broken := migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
		"000002_create_parts.up.sql", "CREATE TABLE IF NOT EXISTS parts (id uuid PRIMARY KEY, kind no_such_type);",
		"000002_create_parts.down.sql", "DROP TABLE IF EXISTS parts;",
	)
	r, _ := newRunner(t, pool, broken, pgmigrate.Options{})
	if err := r.Up(t.Context()); err == nil || !strings.Contains(err.Error(), "no_such_type") {
		t.Fatalf("Up = %v, want the error of migration 2", err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2, Dirty: true})

	// Still broken: recovery re-runs 2, which fails again; state is the same.
	r2, logs2 := newRunner(t, pool, broken, pgmigrate.Options{})
	if err := r2.Up(t.Context()); err == nil {
		t.Fatal("Up with the file still broken = nil, want an error")
	}
	if !strings.Contains(logs2.String(), "recovering a dirty migration") {
		t.Errorf("no recovery log line:\n%s", logs2)
	}
	wantStatus(t, r2, pgmigrate.Status{Applied: true, Version: 2, Dirty: true})

	// Fixed: the next Up forces 1, re-runs 2 and succeeds.
	fixed := migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
		"000002_create_parts.up.sql", "CREATE TABLE IF NOT EXISTS parts (id uuid PRIMARY KEY, kind varchar(255));",
		"000002_create_parts.down.sql", "DROP TABLE IF EXISTS parts;",
	)
	r3, logs3 := newRunner(t, pool, fixed, pgmigrate.Options{})
	if err := r3.Up(t.Context()); err != nil {
		t.Fatalf("Up after fixing the file = %v", err)
	}
	if !strings.Contains(logs3.String(), "recovering a dirty migration") || !strings.Contains(logs3.String(), "dirty_version=2") || !strings.Contains(logs3.String(), "forced_version=1") {
		t.Errorf("recovery log line missing or wrong:\n%s", logs3)
	}
	wantStatus(t, r3, pgmigrate.Status{Applied: true, Version: 2})
	if !exists(t, pool, "parts") {
		t.Fatal("table parts was not created")
	}
}

func TestMigrateDirtyFirstVersion(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id no_such_type);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
	), pgmigrate.Options{})
	if err := r.Up(t.Context()); err == nil {
		t.Fatal("Up = nil, want error")
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 1, Dirty: true})
	r2, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	if err := r2.Up(t.Context()); err != nil {
		t.Fatalf("recovery from dirty version 1 = %v", err)
	}
	wantStatus(t, r2, pgmigrate.Status{Applied: true, Version: 2})
}

func TestMigrateRejectsMultiStatementFile(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS a (id uuid); CREATE TABLE IF NOT EXISTS b (id uuid);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS a;",
	), pgmigrate.Options{})
	if err := r.Up(t.Context()); err == nil || !strings.Contains(err.Error(), "exactly one statement") {
		t.Fatalf("Up = %v, want the one-statement error", err)
	}
	if exists(t, pool, "a") {
		t.Error("table a was created from a rejected file")
	}
}

// holdLock inserts a lock row for another owner, as a running (or crashed)
// runner would have, with its last heartbeat age ago.
func holdLock(t *testing.T, pool *pgxpool.Pool, owner string, age time.Duration) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO schema_migrations_lock (id, owner, acquired_at, heartbeat_at)
		 VALUES (1, $1, now() - $2::float8 * interval '1 second', now() - $2::float8 * interval '1 second')`,
		owner, age.Seconds()); err != nil {
		t.Fatal(err)
	}
}

func lockOwner(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var owner string
	err := pool.QueryRow(t.Context(), `SELECT owner FROM schema_migrations_lock WHERE id = 1`).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestMigrateLockBusyFailsCleanly(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{LockWait: 300 * time.Millisecond, StaleAfter: time.Minute})
	holdLock(t, pool, "other-runner", 0)

	start := time.Now()
	err := r.Up(t.Context())
	if !errors.Is(err, database.ErrLocked) || !strings.Contains(err.Error(), `"other-runner"`) || !strings.Contains(err.Error(), "migrate unlock") {
		t.Fatalf("Up = %v, want database.ErrLocked naming the holder and `migrate unlock`", err)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Errorf("Up waited %s with LockWait 300ms", waited)
	}
	wantStatus(t, r, pgmigrate.Status{})
	if got := lockOwner(t, pool); got != "other-runner" {
		t.Errorf("lock owner = %q, want the other runner's lock untouched", got)
	}

	// Force also needs the lock.
	if err := r.Force(t.Context(), 1); !errors.Is(err, database.ErrLocked) {
		t.Errorf("Force = %v, want database.ErrLocked", err)
	}
}

func TestMigrateLockWaitsForRelease(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{LockWait: 10 * time.Second, StaleAfter: time.Minute})
	holdLock(t, pool, "other-runner", 0)
	go func() {
		time.Sleep(500 * time.Millisecond)
		_, _ = pool.Exec(context.Background(), `DELETE FROM schema_migrations_lock WHERE owner = 'other-runner'`)
	}()
	if err := r.Up(t.Context()); err != nil {
		t.Fatalf("Up = %v, want it to wait for the release and succeed", err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
	if got := lockOwner(t, pool); got != "" {
		t.Errorf("lock still held by %q after Up", got)
	}
}

func TestMigrateStaleLockTakeover(t *testing.T) {
	pool := freshDatabase(t)
	r, logs := newRunner(t, pool, twoMigrations, pgmigrate.Options{LockWait: 5 * time.Second, StaleAfter: time.Minute})
	holdLock(t, pool, "crashed-runner", time.Hour)
	if err := r.Up(t.Context()); err != nil {
		t.Fatalf("Up = %v, want it to take over the stale lock", err)
	}
	if !strings.Contains(logs.String(), "took over a stale migration lock") || !strings.Contains(logs.String(), "crashed-runner") {
		t.Errorf("no takeover log line:\n%s", logs)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
}

// TestMigrateConcurrentRunners: two runners started together both succeed;
// the lock serializes them and the migrations run once.
func TestMigrateConcurrentRunners(t *testing.T) {
	pool := freshDatabase(t)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{LockWait: 30 * time.Second, Owner: "runner-" + string(rune('a'+i))})
		wg.Go(func() { errs[i] = r.Up(t.Context()) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("runner %d: %v", i, err)
		}
	}
	r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
}

// TestMigrateHeartbeat: a held lock's heartbeat moves forward, so a live
// runner is never mistaken for a dead one.
func TestMigrateHeartbeat(t *testing.T) {
	pool := freshDatabase(t)
	ctx := t.Context()
	const staleAfter = 400 * time.Millisecond

	first := migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY, name varchar(255) NOT NULL);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
	)
	r1, _ := newRunner(t, pool, first, pgmigrate.Options{})
	if err := r1.Up(ctx); err != nil {
		t.Fatal(err)
	}

	// Block migration 2 (CREATE INDEX ON things) behind a table lock, so
	// the runner holds the migration lock for several StaleAfter periods.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(context.Background()) }()
	if _, err := blocker.Exec(ctx, `LOCK TABLE things IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	holder, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{StaleAfter: staleAfter, Owner: "holder"})
	upErr := make(chan error, 1)
	go func() { upErr <- holder.Up(ctx) }()

	// Wait until the holder is blocked on migration 2, then watch its heartbeat.
	waitBlockedOnMigration2(t, pool, "holder")
	heartbeat := func() time.Time {
		var at time.Time
		if err := pool.QueryRow(ctx, `SELECT heartbeat_at FROM schema_migrations_lock WHERE id = 1`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := heartbeat()

	// A second runner waiting longer than StaleAfter must not take over a
	// lock whose holder is alive.
	other, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{StaleAfter: staleAfter, LockWait: 3 * staleAfter, Owner: "other"})
	if err := other.Up(ctx); !errors.Is(err, database.ErrLocked) {
		t.Fatalf("second runner: Up = %v, want database.ErrLocked (the holder is alive)", err)
	}
	if after := heartbeat(); !after.After(before) {
		t.Errorf("heartbeat did not advance: before %s, after %s", before, after)
	}

	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-upErr; err != nil {
		t.Fatalf("holder: Up = %v", err)
	}
	wantStatus(t, holder, pgmigrate.Status{Applied: true, Version: 2})
}

var threeMigrations = migrations(
	"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY, name varchar(255) NOT NULL);",
	"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
	"000002_add_things_name_idx.up.sql", "CREATE INDEX IF NOT EXISTS things_name_idx ON things (name);",
	"000002_add_things_name_idx.down.sql", "DROP INDEX IF EXISTS things_name_idx;",
	"000003_create_others.up.sql", "CREATE TABLE IF NOT EXISTS others (id uuid PRIMARY KEY);",
	"000003_create_others.down.sql", "DROP TABLE IF EXISTS others;",
)

// startBlockedOnMigration2 applies migration 1, blocks migration 2 (CREATE
// INDEX ON things) behind a table lock and starts a runner owned by
// "holder" in the background. It returns once the holder has the lock,
// with a function that releases the table lock and the holder's Up error.
func startBlockedOnMigration2(t *testing.T, pool *pgxpool.Pool, opts pgmigrate.Options) (*pgmigrate.Runner, *logBuffer, func(), <-chan error) {
	t.Helper()
	ctx := t.Context()
	first, _ := newRunner(t, pool, migrations(
		"000001_create_things.up.sql", "CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY, name varchar(255) NOT NULL);",
		"000001_create_things.down.sql", "DROP TABLE IF EXISTS things;",
	), pgmigrate.Options{})
	if err := first.Up(ctx); err != nil {
		t.Fatal(err)
	}
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blocker.Rollback(context.Background()) })
	if _, err := blocker.Exec(ctx, `LOCK TABLE things IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	opts.Owner = "holder"
	holder, logs := newRunner(t, pool, threeMigrations, opts)
	upErr := make(chan error, 1)
	go func() { upErr <- holder.Up(ctx) }()
	waitBlockedOnMigration2(t, pool, "holder")
	release := func() {
		if err := blocker.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return holder, logs, release, upErr
}

// stealLock replaces the holder's lock row, as `migrate unlock` followed by
// another runner (or a takeover after a freeze longer than StaleAfter) does.
func stealLock(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `DELETE FROM schema_migrations_lock`); err != nil {
		t.Fatal(err)
	}
	holdLock(t, pool, "intruder", 0)
}

func wantStoppedByLostLock(t *testing.T, pool *pgxpool.Pool, holder *pgmigrate.Runner, err error) {
	t.Helper()
	if !errors.Is(err, pgmigrate.ErrLockLost) || !strings.Contains(err.Error(), "lost the migration lock") {
		t.Fatalf("Up = %v, want pgmigrate.ErrLockLost", err)
	}
	if strings.Contains(err.Error(), "fix the migration") {
		t.Errorf("the error blames the migration: %v", err)
	}
	if exists(t, pool, "others") {
		t.Error("migration 3 ran after the lock was lost")
	}
	wantStatus(t, holder, pgmigrate.Status{Applied: true, Version: 2, Dirty: true})
	if got := lockOwner(t, pool); got != "intruder" {
		t.Errorf("lock owner = %q, want the new owner's lock untouched", got)
	}
}

// TestMigrateStopsWhenHeartbeatFindsLockLost: the heartbeat notices that
// the lock was taken and cancels the statement in flight; nothing after
// it runs.
func TestMigrateStopsWhenHeartbeatFindsLockLost(t *testing.T) {
	pool := freshDatabase(t)
	holder, _, release, upErr := startBlockedOnMigration2(t, pool, pgmigrate.Options{StaleAfter: 400 * time.Millisecond})
	stealLock(t, pool)
	select {
	case err := <-upErr:
		release()
		wantStoppedByLostLock(t, pool, holder, err)
	case <-time.After(5 * time.Second):
		release()
		err := <-upErr
		t.Fatalf("the holder kept waiting on its statement after losing the lock; Up = %v", err)
	}
}

// TestMigrateVersionWriteNeedsLock: the lock is lost while a statement
// runs and the heartbeat has not noticed yet (a freeze); the version
// write after the statement checks ownership and stops the run.
func TestMigrateVersionWriteNeedsLock(t *testing.T) {
	pool := freshDatabase(t)
	holder, _, release, upErr := startBlockedOnMigration2(t, pool, pgmigrate.Options{StaleAfter: time.Hour})
	stealLock(t, pool)
	release()
	wantStoppedByLostLock(t, pool, holder, <-upErr)
}

// TestMigrateDatabaseAhead: an older binary (fewer embedded migrations)
// meets a database migrated by a newer one, as on a CloudFormation
// rollback or a redeploy of an older commit. It leaves the schema alone
// and succeeds with a warning.
func TestMigrateDatabaseAhead(t *testing.T) {
	pool := freshDatabase(t)
	newer, _ := newRunner(t, pool, threeMigrations, pgmigrate.Options{})
	if err := newer.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	older, logs := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	if err := older.Up(t.Context()); err != nil {
		t.Fatalf("Up with fewer migrations than applied = %v, want nil", err)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "newer than the newest embedded migration") {
		t.Errorf("no warning about the database being ahead:\n%s", logs)
	}
	wantStatus(t, older, pgmigrate.Status{Applied: true, Version: 3})
	if got := lockOwner(t, pool); got != "" {
		t.Errorf("lock still held by %q", got)
	}
}

// TestMigrateConcurrentNew: runners created at the same moment on a fresh
// database race on the bookkeeping DDL (CREATE TABLE IF NOT EXISTS raises
// 23505 / 42P07 for the loser on plain Postgres); every one succeeds.
func TestMigrateConcurrentNew(t *testing.T) {
	for range 3 {
		pool := freshDatabase(t)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		start := make(chan struct{})
		for i := range errs {
			wg.Go(func() {
				<-start
				r, err := pgmigrate.New(t.Context(), pool, twoMigrations, pgmigrate.Options{}, slog.New(slog.DiscardHandler))
				if err == nil {
					_ = r.Close()
				}
				errs[i] = err
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("New %d: %v", i, err)
			}
		}
	}
}

func TestMigrateForceVersionUnlock(t *testing.T) {
	pool := freshDatabase(t)
	r, logs := newRunner(t, pool, twoMigrations, pgmigrate.Options{LockWait: time.Second})
	ctx := t.Context()
	if err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}

	if err := r.Force(ctx, 1); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 1})
	if err := r.Up(ctx); err != nil {
		t.Fatalf("Up after force 1 = %v (migration 2 is idempotent and must re-run)", err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})

	if err := r.Force(ctx, 99); err == nil || !strings.Contains(err.Error(), "no migration 000099") {
		t.Errorf("Force(99) = %v, want an unknown-version error", err)
	}
	if err := r.Force(ctx, -2); err == nil {
		t.Error("Force(-2) = nil, want error")
	}
	if err := r.Force(ctx, -1); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, pgmigrate.Status{})

	holdLock(t, pool, "dead-runner", 0)
	if err := r.Unlock(ctx); err != nil {
		t.Fatal(err)
	}
	if got := lockOwner(t, pool); got != "" {
		t.Errorf("lock owner after Unlock = %q, want none", got)
	}
	if !strings.Contains(logs.String(), "dead-runner") {
		t.Errorf("Unlock did not log the removed owner:\n%s", logs)
	}
	if err := r.Unlock(ctx); err != nil {
		t.Errorf("Unlock without a lock = %v, want nil", err)
	}
	if err := r.Up(ctx); err != nil {
		t.Fatalf("Up after force -1 = %v", err)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 2})
}

// history returns the recorded migration history as "version:name" lines.
func history(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT version, name FROM schema_migrations_history ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	var (
		out  []string
		v    int64
		name string
	)
	if _, err := pgx.ForEachRow(rows, []any{&v, &name}, func() error {
		out = append(out, strconv.FormatInt(v, 10)+":"+name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantHistory(t *testing.T, pool *pgxpool.Pool, want ...string) {
	t.Helper()
	if got := history(t, pool); !slices.Equal(got, want) {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

// anotherApp is a different app's migrations with more versions than
// threeMigrations: the trial that ran its migrations on another checkout's
// contract-test database.
var anotherApp = migrations(
	"000001_create_reservations.up.sql", "CREATE TABLE IF NOT EXISTS reservations (id uuid PRIMARY KEY, room varchar(255) NOT NULL);",
	"000001_create_reservations.down.sql", "DROP TABLE IF EXISTS reservations;",
	"000002_create_rooms.up.sql", "CREATE TABLE IF NOT EXISTS rooms (id uuid PRIMARY KEY);",
	"000002_create_rooms.down.sql", "DROP TABLE IF EXISTS rooms;",
	"000003_create_guests.up.sql", "CREATE TABLE IF NOT EXISTS guests (id uuid PRIMARY KEY);",
	"000003_create_guests.down.sql", "DROP TABLE IF EXISTS guests;",
	"000004_create_reservations_room_idx.up.sql", "CREATE INDEX IF NOT EXISTS reservations_room_idx ON reservations (room);",
	"000004_create_reservations_room_idx.down.sql", "DROP INDEX IF EXISTS reservations_room_idx;",
)

func TestMigrateRecordsHistory(t *testing.T) {
	pool := freshDatabase(t)
	r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	ctx := t.Context()
	if err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}
	wantHistory(t, pool, "1:000001_create_things", "2:000002_add_things_name_idx")

	if err := r.Force(ctx, 1); err != nil {
		t.Fatal(err)
	}
	wantHistory(t, pool, "1:000001_create_things")
	if err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}
	wantHistory(t, pool, "1:000001_create_things", "2:000002_add_things_name_idx")
	if err := r.Force(ctx, -1); err != nil {
		t.Fatal(err)
	}
	wantHistory(t, pool)
}

// TestMigrateRefusesAnotherAppsDatabase is the accident this check exists
// for: a database at version 3 from another app's migrations used to make
// golang-migrate skip this app's 000001–000003 and run 000004 on the wrong
// schema, leaving the other app's database at version 4 dirty.
func TestMigrateRefusesAnotherAppsDatabase(t *testing.T) {
	pool := freshDatabase(t)
	theirs, _ := newRunner(t, pool, threeMigrations, pgmigrate.Options{})
	if err := theirs.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	ours, _ := newRunner(t, pool, anotherApp, pgmigrate.Options{})
	err := ours.Up(t.Context())
	if !errors.Is(err, pgmigrate.ErrHistoryMismatch) {
		t.Fatalf("Up on another app's database = %v, want ErrHistoryMismatch", err)
	}
	for _, s := range []string{
		"version 1 was applied as 000001_create_things", "but db/migrations has 000001_create_reservations",
		"Nothing was run", "the database stays at version 3",
	} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not contain %q", err, s)
		}
	}
	wantStatus(t, ours, pgmigrate.Status{Applied: true, Version: 3})
	if exists(t, pool, "reservations_room_idx") || exists(t, pool, "reservations") {
		t.Error("the other app's migrations ran")
	}
	if got := lockOwner(t, pool); got != "" {
		t.Errorf("lock still held by %q", got)
	}
	// The owner of the database is unaffected.
	if err := theirs.Up(t.Context()); err != nil {
		t.Fatalf("the owning app's Up after the refusal = %v", err)
	}
}

// TestMigrateRefusesEditedMigration: changing the statement of an applied
// migration is refused (the change would never reach this database), a
// comment is not a change, and `migrate force` accepts the files.
func TestMigrateRefusesEditedMigration(t *testing.T) {
	pool := freshDatabase(t)
	ctx := t.Context()
	r, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	if err := r.Up(ctx); err != nil {
		t.Fatal(err)
	}

	commented := maps.Clone(twoMigrations)
	commented["000001_create_things.up.sql"] = &fstest.MapFile{Data: []byte(
		"-- things\ncreate table if not exists things (\n    id uuid primary key,\n    name varchar(255) not null\n);\n")}
	rc, _ := newRunner(t, pool, commented, pgmigrate.Options{})
	if err := rc.Up(ctx); err != nil {
		t.Fatalf("Up after reformatting an applied migration = %v, want nil (comments and layout are not changes)", err)
	}

	edited := maps.Clone(twoMigrations)
	edited["000001_create_things.up.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE IF NOT EXISTS things (id uuid PRIMARY KEY, name text NOT NULL);")}
	re, _ := newRunner(t, pool, edited, pgmigrate.Options{})
	err := re.Up(ctx)
	if !errors.Is(err, pgmigrate.ErrHistoryMismatch) || !strings.Contains(err.Error(), "edited after it was applied") {
		t.Fatalf("Up after editing an applied migration = %v, want ErrHistoryMismatch (edited)", err)
	}
	if err := re.Force(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := re.Up(ctx); err != nil {
		t.Fatalf("Up after force = %v, want nil (force records the files as applied)", err)
	}
	wantStatus(t, re, pgmigrate.Status{Applied: true, Version: 2})
}

// TestMigrateBackfillsLegacyHistory: a database migrated before the history
// existed (no rows) keeps working; its history is recorded from the files,
// and from then on another app's migrations are refused.
func TestMigrateBackfillsLegacyHistory(t *testing.T) {
	pool := freshDatabase(t)
	ctx := t.Context()
	old, _ := newRunner(t, pool, twoMigrations, pgmigrate.Options{})
	if err := old.Up(ctx); err != nil {
		t.Fatal(err)
	}
	// What a database migrated by the previous pgmigrate looks like.
	if _, err := pool.Exec(ctx, `DROP TABLE schema_migrations_history`); err != nil {
		t.Fatal(err)
	}

	r, logs := newRunner(t, pool, threeMigrations, pgmigrate.Options{})
	if err := r.Up(ctx); err != nil {
		t.Fatalf("Up on a database without history = %v", err)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "before pgmigrate kept a history") {
		t.Errorf("no warning about the backfill:\n%s", logs)
	}
	wantStatus(t, r, pgmigrate.Status{Applied: true, Version: 3})
	wantHistory(t, pool, "1:000001_create_things", "2:000002_add_things_name_idx", "3:000003_create_others")

	other, _ := newRunner(t, pool, anotherApp, pgmigrate.Options{})
	if err := other.Up(ctx); !errors.Is(err, pgmigrate.ErrHistoryMismatch) {
		t.Fatalf("another app after the backfill: Up = %v, want ErrHistoryMismatch", err)
	}
}

// TestMigrateRefusesAnotherAppsLegacyDatabase: with no history to compare,
// a backfill first checks that the tables and indexes the files create
// exist, so another app's pre-history database is refused too, and
// nothing is recorded.
func TestMigrateRefusesAnotherAppsLegacyDatabase(t *testing.T) {
	pool := freshDatabase(t)
	ctx := t.Context()
	theirs, _ := newRunner(t, pool, threeMigrations, pgmigrate.Options{})
	if err := theirs.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM schema_migrations_history`); err != nil {
		t.Fatal(err)
	}
	ours, _ := newRunner(t, pool, anotherApp, pgmigrate.Options{})
	err := ours.Up(ctx)
	if !errors.Is(err, pgmigrate.ErrHistoryMismatch) || !strings.Contains(err.Error(), "table reservations") || !strings.Contains(err.Error(), "no recorded history") {
		t.Fatalf("Up on another app's legacy database = %v, want ErrHistoryMismatch naming the missing table", err)
	}
	wantStatus(t, ours, pgmigrate.Status{Applied: true, Version: 3})
	wantHistory(t, pool)
	if exists(t, pool, "reservations_room_idx") {
		t.Error("migration 000004 ran")
	}
}

// waitBlockedOnMigration2 waits until owner holds the migration lock and its
// migration 2 (CREATE INDEX ON things) is waiting for the table lock. The
// lock owner alone is not enough: Up takes the lock for its checks
// (history, dirty recovery), releases it, and takes it again for
// golang-migrate's Up, so a second runner started in between could win.
func waitBlockedOnMigration2(t *testing.T, pool *pgxpool.Pool, owner string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query ILIKE '%CREATE INDEX%things_name_idx%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting && lockOwner(t, pool) == owner {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never reached migration 2 (lock owner %q)", owner, lockOwner(t, pool))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
