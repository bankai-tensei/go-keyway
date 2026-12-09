package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Dialect selects how the application connects to Postgres.
type Dialect string

const (
	// DialectPostgres is plain Postgres: local compose and Neon. The
	// connection comes from DATABASE_URL.
	DialectPostgres Dialect = "postgres"
	// DialectDSQL is Aurora DSQL: IAM token authentication against
	// DSQL_ENDPOINT, CREATE INDEX rewritten to ASYNC by the migration driver.
	DialectDSQL Dialect = "dsql"
)

// Postgres is the database configuration shared by every entrypoint that
// talks to Postgres (cmd/api, cmd/migrate, ...).
type Postgres struct {
	// Dialect is DB_DIALECT: postgres (default) | dsql.
	Dialect Dialect
	// URL is DATABASE_URL, the application's connection string (dialect
	// postgres only). On Neon use the -pooler endpoint. Default: the
	// compose database, postgres://app:app@localhost:$PG_PORT/app?sslmode=disable
	// (PG_PORT default 5432), so `make dev` and the tests need no .env.
	URL string
	// MigrateURL is DATABASE_MIGRATE_URL, the connection string used by
	// cmd/migrate (dialect postgres only). On Neon use the direct (non
	// -pooler) endpoint. Default: URL.
	MigrateURL string
	// DSQLEndpoint is DSQL_ENDPOINT, the cluster host
	// <cluster-id>.dsql.<region>.on.aws (dialect dsql only, required there).
	DSQLEndpoint string
	// Region is AWS_REGION (set by Lambda), used to sign DSQL tokens.
	// Default: the region in DSQLEndpoint.
	Region string
	// User is DB_USER, the DSQL database role (default admin). "admin"
	// signs admin tokens (dsql:DbConnectAdmin); any other role signs
	// custom-role tokens (dsql:DbConnect).
	User string
	// MaxConns is DB_MAX_CONNS, the pool size (default 2: one Lambda
	// instance serves one request at a time).
	MaxConns int
}

// loadPostgres reads the Postgres variables into e's error list.
func loadPostgres(e *env) Postgres {
	port := e.intRange("PG_PORT", 5432, 1, 65535)
	cfg := Postgres{
		Dialect:      Dialect(e.str("DB_DIALECT", string(DialectPostgres))),
		URL:          e.str("DATABASE_URL", fmt.Sprintf("postgres://app:app@localhost:%d/app?sslmode=disable", port)),
		DSQLEndpoint: e.str("DSQL_ENDPOINT", ""),
		User:         e.str("DB_USER", "admin"),
		MaxConns:     e.intRange("DB_MAX_CONNS", 2, 1, 100),
	}
	cfg.MigrateURL = e.str("DATABASE_MIGRATE_URL", cfg.URL)
	cfg.Region = e.str("AWS_REGION", regionFromDSQLEndpoint(cfg.DSQLEndpoint))

	switch cfg.Dialect {
	case DialectPostgres:
	case DialectDSQL:
		if cfg.DSQLEndpoint == "" {
			e.fail("DSQL_ENDPOINT", "is required when DB_DIALECT=dsql (the cluster host, <cluster-id>.dsql.<region>.on.aws)")
		} else if strings.Contains(cfg.DSQLEndpoint, "/") || strings.Contains(cfg.DSQLEndpoint, ":") {
			e.fail("DSQL_ENDPOINT", "%q must be a bare host name, without scheme, port or path", cfg.DSQLEndpoint)
		}
		if cfg.Region == "" && cfg.DSQLEndpoint != "" {
			e.fail("AWS_REGION", "is required: it cannot be derived from DSQL_ENDPOINT %q", cfg.DSQLEndpoint)
		}
	default:
		e.fail("DB_DIALECT", "%q is not one of postgres|dsql", cfg.Dialect)
	}
	return cfg
}

// regionFromDSQLEndpoint returns <region> from <id>.dsql.<region>.on.aws,
// or "".
func regionFromDSQLEndpoint(host string) string {
	parts := strings.Split(strings.TrimSuffix(host, "."), ".")
	if len(parts) == 5 && parts[1] == "dsql" && parts[3] == "on" && parts[4] == "aws" {
		return parts[2]
	}
	return ""
}

func (e *env) str(key, def string) string {
	if v, ok := e.raw(key); ok {
		return v
	}
	return def
}

// PostgresTest is the configuration of the Postgres contract tests
// (internal/repository/pg, `make test-contract`). The tests empty tables
// and leave fixtures behind, so they never run on the configured database:
//
//   - Dialect postgres (compose, Neon): a dedicated database on the same
//     server, "<dbname>_contracttest_<project>" where <dbname> is the
//     database of DATABASE_MIGRATE_URL and <project> the compose project
//     (COMPOSE_PROJECT_NAME, default: the checkout directory's name, as
//     docker compose does). The tests create it if missing (connecting
//     with AdminURL) and migrate it; the configured database is never
//     opened. Naming it after the project means two checkouts never share
//     a test database, even when one reaches the other's server.
//   - Dialect dsql: a cluster has a single database (postgres) and no CREATE
//     DATABASE, so the tests run on the configured cluster as-is and DELETE
//     EVERY ROW of its tables. That requires PG_TEST_ALLOW_DSQL=true.
type PostgresTest struct {
	// Postgres is the connection under test: URL and MigrateURL name
	// Database (dialect postgres), or the configured cluster (dialect dsql).
	Postgres
	// AdminURL is the configured DATABASE_MIGRATE_URL. The tests use it
	// only to create Database. "" for dsql.
	AdminURL string
	// Database is the test database name. "" for dsql.
	Database string
	// EnvFile is the checkout's .env that completed the environment, or ""
	// (named in connection errors).
	EnvFile string
}

// ContractTestDBSuffix is appended to the configured database name, before
// the project suffix, to name the contract-test database.
const ContractTestDBSuffix = "_contracttest"

// maxIdentifier is Postgres's identifier length limit (NAMEDATALEN - 1).
const maxIdentifier = 63

// LoadPostgresTest reads PostgresTest from the process environment and the
// checkout's .env (dotenv.go).
func LoadPostgresTest() (PostgresTest, error) {
	lookup, local, err := processEnv()
	if err != nil {
		return PostgresTest{}, err
	}
	cfg, err := loadPostgresTest(lookup, local.defaultProject())
	cfg.EnvFile = local.File
	return cfg, err
}

// loadPostgresTest reads PostgresTest; defaultProject is the compose
// project when COMPOSE_PROJECT_NAME is unset.
func loadPostgresTest(lookup LookupFunc, defaultProject string) (PostgresTest, error) {
	e := env{lookup: lookup}
	cfg := PostgresTest{Postgres: loadPostgres(&e)}
	project := e.str("COMPOSE_PROJECT_NAME", defaultProject)
	allowDSQL := false
	if v, ok := e.raw("PG_TEST_ALLOW_DSQL"); ok {
		b, err := strconv.ParseBool(v)
		if err != nil {
			e.fail("PG_TEST_ALLOW_DSQL", "%q is not a boolean (true|false)", v)
		}
		allowDSQL = b
	}
	switch cfg.Dialect {
	case DialectDSQL:
		if !allowDSQL {
			e.fail("DB_DIALECT", "the contract tests would run on the DSQL cluster %q itself and DELETE EVERY ROW of its tables "+
				"(DSQL has a single database, so there is no separate test database); set PG_TEST_ALLOW_DSQL=true to allow that", cfg.DSQLEndpoint)
		}
	case DialectPostgres:
		admin, err := url.Parse(cfg.MigrateURL)
		name := ""
		if err == nil {
			name = strings.TrimPrefix(admin.Path, "/")
		}
		if err != nil || (admin.Scheme != "postgres" && admin.Scheme != "postgresql") || name == "" || strings.Contains(name, "/") {
			e.fail("DATABASE_MIGRATE_URL", "must be a postgres:// URL naming a database, so the contract tests can use <dbname>%s_<project> next to it", ContractTestDBSuffix)
			break
		}
		cfg.AdminURL = cfg.MigrateURL
		base := name + ContractTestDBSuffix
		cfg.Database = base + projectSuffix(project, maxIdentifier-len(base))
		cfg.MigrateURL = withDatabase(admin, cfg.Database)
		if app, err := url.Parse(cfg.URL); err == nil && app.Path != "" {
			cfg.URL = withDatabase(app, cfg.Database)
		} else {
			e.fail("DATABASE_URL", "must be a postgres:// URL naming a database, so the contract tests can use <dbname>%s_<project> next to it", ContractTestDBSuffix)
		}
	}
	return cfg, e.err()
}

// withDatabase returns u with its database (path) replaced by name.
func withDatabase(u *url.URL, name string) string {
	c := *u
	c.Path, c.RawPath = "/"+name, ""
	return c.String()
}
