// Package pgpool creates the pgx connection pool for every Postgres dialect
// (local compose, Neon, Aurora DSQL). Create the pool once per process,
// outside the Lambda handler, and pass it down explicitly.
//
// The settings are the same for every dialect, so local tests exercise the
// production path:
//
//   - QueryExecModeDescribeExec: no client-side statement cache. DSQL
//     invalidates cached statements on schema changes, and Neon's -pooler
//     (PgBouncer, transaction mode) cannot keep named statements.
//   - Connections are recycled after 55 minutes (DSQL closes them at 60) and
//     after a short idle time, and a connection idle for more than a second
//     is pinged when acquired. Background health checks cannot be relied on
//     because Lambda freezes the process between invocations.
package pgpool

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

// Pool settings shared by every dialect.
const (
	maxConnLifetime = 55 * time.Minute
	maxConnIdleTime = time.Minute
	pingIfIdleFor   = time.Second
	pingTimeout     = 2 * time.Second
	// migrateMaxConns: the migration driver holds one connection for the
	// running statement and one for its lock heartbeat.
	migrateMaxConns = 4
)

// New returns the application pool: DATABASE_URL (dialect postgres) or
// DSQL_ENDPOINT with IAM tokens (dialect dsql), at most cfg.MaxConns
// connections. It does not connect until first use.
func New(ctx context.Context, cfg config.Postgres) (*pgxpool.Pool, error) {
	return newPool(ctx, cfg, cfg.URL, int32(cfg.MaxConns))
}

// NewForMigrations returns the pool cmd/migrate uses: DATABASE_MIGRATE_URL
// (dialect postgres; Neon's direct endpoint) or DSQL_ENDPOINT (dialect dsql).
func NewForMigrations(ctx context.Context, cfg config.Postgres) (*pgxpool.Pool, error) {
	return newPool(ctx, cfg, cfg.MigrateURL, migrateMaxConns)
}

func newPool(ctx context.Context, cfg config.Postgres, url string, maxConns int32) (*pgxpool.Pool, error) {
	var (
		pc  *pgxpool.Config
		err error
	)
	switch cfg.Dialect {
	case config.DialectDSQL:
		pc, err = dsqlConfig(ctx, cfg)
	case config.DialectPostgres:
		pc, err = pgxpool.ParseConfig(url)
	default:
		err = fmt.Errorf("unknown dialect %q", cfg.Dialect)
	}
	if err != nil {
		return nil, fmt.Errorf("pgpool: %w", err)
	}
	applyCommon(pc, maxConns)
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, fmt.Errorf("pgpool: %w", err)
	}
	return pool, nil
}

// applyCommon sets what is the same for every dialect.
func applyCommon(pc *pgxpool.Config, maxConns int32) {
	pc.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeDescribeExec
	pc.MaxConns = maxConns
	pc.MinConns = 0
	pc.MaxConnLifetime = maxConnLifetime
	pc.MaxConnLifetimeJitter = 0
	pc.MaxConnIdleTime = maxConnIdleTime
	pc.PingTimeout = pingTimeout
	pc.ShouldPing = func(_ context.Context, p pgxpool.ShouldPingParams) bool {
		return p.IdleDuration >= pingIfIdleFor
	}
}
