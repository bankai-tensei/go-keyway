//go:build contract

package pg

// Shared setup of the `contract` tests in this package (make test-contract,
// compose Postgres). Per-resource tests (<resource>_contract_test.go) use
// testDB and resetTable; nothing resource-specific lives here.
//
// The database is opened by internal/platform/pgtest, which the
// service-level contract tests in internal/app share: it is never the
// database `make dev` uses (see that package).

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgtest"
)

var (
	// testCfg is the configuration of the test database (see above).
	testCfg config.Postgres
	// testPool is the application pool the repositories run on.
	testPool *pgxpool.Pool
	// testDB wraps testPool; pass it to New<Resource>Repository.
	testDB *DB
)

// TestMain applies db/migrations to the test database through pgmigrate
// (pgtest.Open), exactly as cmd/migrate does, so `make test-contract`
// needs nothing but compose.
func TestMain(m *testing.M) {
	pool, cfg, err := pgtest.Open(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "pg contract tests:", err)
		os.Exit(1)
	}
	testCfg, testPool = cfg, pool
	testDB = NewDB(testPool, slog.New(slog.DiscardHandler))
	code := m.Run()
	pool.Close()
	os.Exit(code)
}

// resetTable returns a contracttest Harness.Reset that empties table
// (pgtest.ResetTable).
func resetTable(table string) func(context.Context) error {
	return func(ctx context.Context) error {
		return pgtest.ResetTable(ctx, testPool, table)
	}
}
