package pgmigrate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	"github.com/golang-migrate/migrate/v4/source"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Runner applies migrations. It is not safe for concurrent use; separate
// processes coordinate through the lock row.
type Runner struct {
	drv *driver
	src source.Driver
	m   *migrate.Migrate
	log *slog.Logger
}

// Status is the database's migration state.
type Status struct {
	// Applied is false when no migration has ever been applied.
	Applied bool
	// Version is the last applied (or attempted, when Dirty) migration.
	Version uint
	// Dirty means migration Version started but did not finish. Runner.Up
	// recovers from it by forcing the previous version and re-running
	// Version (every migration is one idempotent statement).
	Dirty bool
}

func (s Status) String() string {
	switch {
	case !s.Applied:
		return "no migrations applied"
	case s.Dirty:
		return fmt.Sprintf("version %d (dirty)", s.Version)
	default:
		return fmt.Sprintf("version %d", s.Version)
	}
}

// New returns a Runner for the golang-migrate files (NNNNNN_name.up.sql /
// .down.sql) at the root of migrations, applied through pool. It creates
// the bookkeeping tables if they do not exist. Close it when done; the pool
// stays open.
func New(ctx context.Context, pool *pgxpool.Pool, migrations fs.FS, opts Options, log *slog.Logger) (*Runner, error) {
	opts = opts.withDefaults()
	src, err := iofs.New(migrations, ".")
	if err != nil {
		return nil, fmt.Errorf("pgmigrate: read migrations: %w", err)
	}
	files, err := fileIdentities(src)
	if err != nil {
		_ = src.Close()
		return nil, err
	}
	drv, err := newDriver(ctx, pool, opts, files, log)
	if err != nil {
		_ = src.Close()
		return nil, err
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgmigrate", drv)
	if err != nil {
		_ = src.Close()
		return nil, fmt.Errorf("pgmigrate: %w", err)
	}
	// The driver enforces LockWait itself with a helpful error; golang-
	// migrate's own timeout is only a backstop.
	m.LockTimeout = opts.LockWait + 30*time.Second
	r := &Runner{drv: drv, src: src, m: m, log: log}
	m.Log = migrateLogger{r}
	return r, nil
}

// Close releases the source and stops the lock heartbeat.
func (r *Runner) Close() error {
	serr, derr := r.m.Close()
	return errors.Join(serr, derr)
}

// Up applies every pending migration. A dirty version left by a failed run
// is recovered first: the previous version is forced and the dirty
// migration runs again.
func (r *Runner) Up(ctx context.Context) error {
	r.drv.setContext(ctx)
	if _, err := r.src.First(); errors.Is(err, fs.ErrNotExist) {
		r.log.InfoContext(ctx, "no migrations to apply")
		return nil
	} else if err != nil {
		return fmt.Errorf("pgmigrate: read migrations: %w", err)
	}
	ahead, err := r.prepare(ctx)
	if err != nil {
		return r.upError(ctx, err)
	}
	if ahead {
		return nil
	}
	err = r.m.Up()
	st, verr := r.Version(ctx)
	switch {
	case errors.Is(err, migrate.ErrNoChange):
		r.log.InfoContext(ctx, "migrations are up to date", slog.String("status", st.String()))
		return nil
	case err != nil:
		return r.upError(ctx, err)
	case verr != nil:
		return verr
	}
	r.log.InfoContext(ctx, "migrations applied", slog.String("status", st.String()))
	return nil
}

// upError explains a failed Up, with the version it stopped at.
func (r *Runner) upError(ctx context.Context, err error) error {
	st, verr := r.Version(ctx)
	at := st.String()
	if verr != nil {
		at = "unknown version: " + verr.Error()
	}
	if lostErr, ok := errors.AsType[*lockLostError](err); ok {
		return fmt.Errorf("pgmigrate: up: %w. Now at %s. Another runner may be migrating: let it finish, "+
			"then run `migrate up` again (a dirty version is recovered automatically)", lostErr, at)
	}
	if errors.Is(err, database.ErrLocked) {
		return err
	}
	if errors.Is(err, ErrHistoryMismatch) {
		return fmt.Errorf("pgmigrate: up: %w (the database stays at %s)", err, at)
	}
	return fmt.Errorf("pgmigrate: up: %w (now at %s; fix the migration and run `migrate up` again, it recovers automatically)", err, at)
}

// prepare runs under the lock before m.Up. It reports ahead = true when
// the database is at a clean version newer than every embedded migration
// (an older binary: a CloudFormation rollback re-runs the previous migrate
// function, or an older commit is redeployed). There is nothing such a
// binary can apply, and golang-migrate would fail on the unknown version,
// so Up leaves the schema as it is (migrations are expand-only, so the
// older code runs on the newer schema). Otherwise a dirty version is
// recovered: the previous version is forced so m.Up re-runs the dirty one.
// Before either, the recorded history must match the embedded files
// (ErrHistoryMismatch, history.go).
func (r *Runner) prepare(ctx context.Context) (ahead bool, err error) {
	if err := r.drv.Lock(); err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, r.drv.Unlock()) }()

	v, dirty, err := r.drv.Version()
	if err != nil {
		return false, err
	}
	newest, err := r.newest()
	if err != nil {
		return false, err
	}
	if err := r.drv.verifyHistory(r.drv.workContext(), v, dirty, newest); err != nil {
		return false, err
	}
	if !dirty {
		if v == database.NilVersion {
			return false, nil
		}
		if uint(v) > newest {
			r.log.WarnContext(ctx, "the database is at a version newer than the newest embedded migration; leaving the schema as it is "+
				"(an older build: a CloudFormation rollback or a redeploy of an older commit)",
				slog.Int("database_version", v), slog.Uint64("newest_embedded", uint64(newest)))
			return true, nil
		}
		return false, nil
	}
	return false, r.recoverDirty(ctx, v)
}

// newest returns the version of the newest embedded migration.
func (r *Runner) newest() (uint, error) {
	v, err := r.src.First()
	if err != nil {
		return 0, fmt.Errorf("pgmigrate: read migrations: %w", err)
	}
	for {
		next, err := r.src.Next(v)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return v, nil
		case err != nil:
			return 0, fmt.Errorf("pgmigrate: read migrations: %w", err)
		}
		v = next
	}
}

// recoverDirty forces the version before the dirty version v (the caller
// holds the lock), so that m.Up re-runs the dirty migration.
func (r *Runner) recoverDirty(ctx context.Context, v int) error {
	prev := database.NilVersion
	if v >= 0 {
		if !r.has(uint(v)) {
			return fmt.Errorf("pgmigrate: version %d is dirty but migration %06d is not in db/migrations; "+
				"restore the file, or repair the schema by hand and run `migrate force <version>`", v, v)
		}
		p, perr := r.src.Prev(uint(v))
		switch {
		case perr == nil:
			prev = int(p)
		case !errors.Is(perr, fs.ErrNotExist):
			return fmt.Errorf("pgmigrate: read migrations: %w", perr)
		}
	}
	r.log.WarnContext(ctx, "recovering a dirty migration: forcing the previous version and running it again",
		slog.Int("dirty_version", v), slog.Int("forced_version", prev))
	return r.drv.SetVersion(prev, false)
}

// has reports whether the source has an up migration for version.
func (r *Runner) has(version uint) bool {
	body, _, err := r.src.ReadUp(version)
	if err != nil {
		return false
	}
	_ = body.Close()
	return true
}

// Version returns the current migration state.
func (r *Runner) Version(ctx context.Context) (Status, error) {
	r.drv.setContext(ctx)
	v, dirty, err := r.drv.Version()
	if err != nil {
		return Status{}, err
	}
	if v == database.NilVersion {
		return Status{Dirty: dirty}, nil
	}
	return Status{Applied: true, Version: uint(v), Dirty: dirty}, nil
}

// Force sets the version without running anything and clears the dirty
// flag. version -1 means "no migration applied". It records the embedded
// files up to version as the applied history (history.go), which is also
// how an applied migration that was changed on purpose is accepted. Use it
// only after making sure the schema matches; Up already recovers dirty
// versions.
func (r *Runner) Force(ctx context.Context, version int) error {
	r.drv.setContext(ctx)
	if version < database.NilVersion {
		return fmt.Errorf("pgmigrate: force: version %d is invalid (use -1 for none)", version)
	}
	if version >= 0 && !r.has(uint(version)) {
		return fmt.Errorf("pgmigrate: force: there is no migration %06d in db/migrations", version)
	}
	r.drv.setForcing(true)
	defer r.drv.setForcing(false)
	if err := r.m.Force(version); err != nil {
		return fmt.Errorf("pgmigrate: force: %w", err)
	}
	r.log.WarnContext(ctx, "forced migration version", slog.Int("version", version))
	return nil
}

// Unlock removes the migration lock whoever holds it. Use it only when the
// holder is known to be dead and waiting for the lock to go stale is not
// an option.
func (r *Runner) Unlock(ctx context.Context) error {
	r.drv.setContext(ctx)
	h, err := r.drv.forceUnlock(ctx)
	if err != nil {
		return err
	}
	if h == nil {
		r.log.InfoContext(ctx, "migration lock was not held")
		return nil
	}
	r.log.WarnContext(ctx, "removed the migration lock",
		slog.String("owner", h.Owner), slog.Time("acquired_at", h.AcquiredAt), slog.Time("heartbeat_at", h.HeartbeatAt))
	return nil
}

// migrateLogger forwards golang-migrate's progress lines to slog.
type migrateLogger struct{ r *Runner }

func (l migrateLogger) Printf(format string, v ...any) {
	l.r.log.InfoContext(l.r.drv.context(), "migrate: "+strings.TrimSpace(fmt.Sprintf(format, v...)))
}

func (l migrateLogger) Verbose() bool { return false }
