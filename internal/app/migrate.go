package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/bankai-tensei/go-keyway/db"
	dynamogen "github.com/bankai-tensei/go-keyway/internal/gen/dynamo"
	"github.com/bankai-tensei/go-keyway/internal/platform/awsclient"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgmigrate"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgpool"
)

// MigrateUsage lists the subcommands of Migrator.Run.
const MigrateUsage = `subcommands:
  up           apply pending migrations (recovers a dirty version automatically);
               against DynamoDB Local, also create the tables in db/dynamo
  version      print the current version
  force <n>    set the version to n without running anything (-1: none)
  unlock       remove the migration lock, whoever holds it`

// Migrator applies db/migrations (embedded) to the configured database.
type Migrator struct {
	r   *pgmigrate.Runner
	log *slog.Logger
	// localTables creates the DynamoDB tables in DynamoDB Local. It is nil
	// on AWS, where the tables are created by CDK (infra/tables_gen.go).
	localTables func(ctx context.Context) error
}

// NewMigrator connects with the migration URL (DATABASE_MIGRATE_URL, or
// DSQL_ENDPOINT on DSQL) and prepares the runner. Call the Cleanup when
// done.
func NewMigrator(ctx context.Context, cfg config.Migrate, log *slog.Logger) (*Migrator, Cleanup, error) {
	pool, err := pgpool.NewForMigrations(ctx, cfg.Postgres)
	if err != nil {
		return nil, nil, err
	}
	r, err := pgmigrate.New(ctx, pool, db.Migrations(), pgmigrate.Options{
		DSQL:       cfg.Postgres.Dialect == config.DialectDSQL,
		LockWait:   cfg.LockWait,
		StaleAfter: cfg.LockStaleAfter,
	}, log)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	cleanup := func(context.Context) error {
		err := r.Close()
		pool.Close()
		return err
	}
	m := &Migrator{r: r, log: log}
	if cfg.Dynamo.Local() {
		awsCfg, err := awsclient.LoadConfig(ctx)
		if err != nil {
			_ = cleanup(ctx)
			return nil, nil, err
		}
		dynamoDB := awsclient.NewDynamo(awsCfg, cfg.Dynamo)
		m.localTables = func(ctx context.Context) error { return dynamogen.EnsureTables(ctx, dynamoDB) }
	}
	return m, cleanup, nil
}

// up applies the Postgres migrations and, against DynamoDB Local, creates
// the tables declared in db/dynamo.
func (m *Migrator) up(ctx context.Context) error {
	if err := m.r.Up(ctx); err != nil {
		return err
	}
	if m.localTables == nil {
		return nil
	}
	if err := m.localTables(ctx); err != nil {
		return fmt.Errorf("create DynamoDB Local tables: %w", err)
	}
	m.log.InfoContext(ctx, "DynamoDB Local tables are up to date")
	return nil
}

// ErrMigrateUsage is returned by Run for an unknown subcommand or bad
// arguments.
var ErrMigrateUsage = errors.New("usage error")

// Run executes one subcommand: args is the subcommand and its arguments,
// e.g. ["up"] or ["force", "3"]. It is the seam shared by the CLI and,
// later, the Lambda handler of cmd/migrate.
func (m *Migrator) Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: missing subcommand\n%s", ErrMigrateUsage, MigrateUsage)
	}
	switch cmd, rest := args[0], args[1:]; {
	case cmd == "up" && len(rest) == 0:
		return m.up(ctx)
	case cmd == "version" && len(rest) == 0:
		st, err := m.r.Version(ctx)
		if err != nil {
			return err
		}
		m.log.InfoContext(ctx, "migration status", slog.String("status", st.String()),
			slog.Bool("applied", st.Applied), slog.Uint64("version", uint64(st.Version)), slog.Bool("dirty", st.Dirty))
		return nil
	case cmd == "force" && len(rest) == 1:
		n, err := strconv.Atoi(rest[0])
		if err != nil {
			return fmt.Errorf("%w: force: %q is not an integer\n%s", ErrMigrateUsage, rest[0], MigrateUsage)
		}
		return m.r.Force(ctx, n)
	case cmd == "unlock" && len(rest) == 0:
		return m.r.Unlock(ctx)
	default:
		return fmt.Errorf("%w: %q\n%s", ErrMigrateUsage, args, MigrateUsage)
	}
}
