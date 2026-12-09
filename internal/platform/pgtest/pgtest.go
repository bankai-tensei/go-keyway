// Package pgtest opens the Postgres database of the `contract` tests
// (make test-contract): the repository tests in internal/repository/pg and
// the service-level tests in internal/app that run real repositories
// (docs/agents/testing.md 「実 DB で service を確かめる」).
//
// The tests never touch the database `make dev` uses (config.PostgresTest):
// with DB_DIALECT=postgres they run in "<dbname>_contracttest_<project>" on
// the same server (one per compose project, so per checkout), created here
// if missing and migrated like any other database. The settings come from
// the environment completed by the checkout's .env, so a plain `go test`
// reaches this checkout's compose, not another one's (config/dotenv.go);
// pgmigrate refuses a database whose applied migrations are not this app's.
// With DB_DIALECT=dsql they run on the configured cluster itself and only
// when PG_TEST_ALLOW_DSQL=true (they DELETE EVERY ROW of its tables).
//
// Only _test.go files import this package (depguard rule `pgtest`).
package pgtest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/db"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgmigrate"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgpool"
)

// MaxConns is the size of the pool Open returns: the concurrency tests
// hold several connections at once.
const MaxConns = 8

// Open creates the test database if it is missing, applies db/migrations
// to it through pgmigrate (exactly as cmd/migrate does), and returns the
// application pool on it with its configuration. The caller closes the
// pool.
func Open(ctx context.Context) (*pgxpool.Pool, config.Postgres, error) {
	cfg, err := config.LoadPostgresTest()
	if err != nil {
		return nil, config.Postgres{}, err
	}
	if cfg.Database != "" {
		if err := ensureDatabase(ctx, cfg); err != nil {
			return nil, config.Postgres{}, err
		}
	}
	pc := cfg.Postgres
	pc.MaxConns = MaxConns
	if err := migrate(ctx, pc); err != nil {
		return nil, config.Postgres{}, fmt.Errorf("%w [test database: %s]", err, where(cfg))
	}
	pool, err := pgpool.New(ctx, pc)
	if err != nil {
		return nil, config.Postgres{}, err
	}
	return pool, pc, nil
}

var shared struct {
	once sync.Once
	pool *pgxpool.Pool
	err  error
}

// Pool returns a pool shared by every test of the process, opened by Open
// on first use (it stays open until the process exits). It fails t if the
// database cannot be opened. Tests that share it must not run in parallel
// with tests that reset the same tables.
func Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	shared.once.Do(func() {
		// The pool outlives the test that opens it.
		shared.pool, _, shared.err = Open(context.WithoutCancel(t.Context()))
	})
	if shared.err != nil {
		t.Fatalf("pgtest: %v", shared.err)
	}
	return shared.pool
}

// ResetTable empties table in batches of 1,000 rows (Aurora DSQL: no
// TRUNCATE, at most 3,000 rows per transaction). The table must have an
// id column.
func ResetTable(ctx context.Context, pool *pgxpool.Pool, table string) error {
	name := pgx.Identifier{table}.Sanitize()
	query := `DELETE FROM ` + name + ` WHERE id IN (SELECT id FROM ` + name + ` LIMIT 1000)`
	for {
		tag, err := pool.Exec(ctx, query)
		if err != nil {
			return fmt.Errorf("reset %s: %w", table, err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
	}
}

func migrate(ctx context.Context, cfg config.Postgres) error {
	pool, err := pgpool.NewForMigrations(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	r, err := pgmigrate.New(ctx, pool, db.Migrations(), pgmigrate.Options{DSQL: cfg.Dialect == config.DialectDSQL}, slog.New(slog.DiscardHandler))
	if err != nil {
		return fmt.Errorf("migrations: %w (is compose up? `make test-contract` starts it)", err)
	}
	defer func() { _ = r.Close() }()
	if err := r.Up(ctx); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	return nil
}

// ensureDatabase creates the test database cfg.Database if it does not
// exist, connecting to the configured database (cfg.AdminURL) only for that.
func ensureDatabase(ctx context.Context, cfg config.PostgresTest) error {
	admin := cfg.Postgres
	admin.MigrateURL = cfg.AdminURL
	pool, err := pgpool.NewForMigrations(ctx, admin)
	if err != nil {
		return err
	}
	defer pool.Close()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, cfg.Database).Scan(&exists); err != nil {
		return fmt.Errorf("look up database %s: %w (is compose up? `make test-contract` starts it) [test database: %s]", cfg.Database, err, where(cfg))
	}
	if exists {
		return nil
	}
	_, err = pool.Exec(ctx, `CREATE DATABASE `+pgx.Identifier{cfg.Database}.Sanitize())
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42P04" { // duplicate_database: created concurrently
		return nil
	}
	if err != nil {
		return fmt.Errorf("create database %s: %w", cfg.Database, err)
	}
	return nil
}

// where describes the test database and where its settings came from, for
// errors: which checkout's compose a failing run was trying to reach.
func where(cfg config.PostgresTest) string {
	target := cfg.DSQLEndpoint
	if cfg.Dialect == config.DialectPostgres {
		target = cfg.Database
		if u, err := url.Parse(cfg.MigrateURL); err == nil {
			target = u.Host + "/" + cfg.Database
		}
	}
	if cfg.EnvFile == "" {
		return target + ", from the environment (no .env in this checkout)"
	}
	return target + ", from the environment and " + cfg.EnvFile
}
