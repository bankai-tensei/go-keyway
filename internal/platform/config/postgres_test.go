package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

// defaultDynamo is what (*env).dynamo returns with no variables set.
var defaultDynamo = Dynamo{TablePrefix: "go-keyway-local", Endpoint: "http://localhost:8000"}

// defaultPostgres is what loadPostgres returns with no variables set.
var defaultPostgres = Postgres{
	Dialect:    DialectPostgres,
	URL:        "postgres://app:app@localhost:5432/app?sslmode=disable",
	MigrateURL: "postgres://app:app@localhost:5432/app?sslmode=disable",
	User:       "admin",
	MaxConns:   2,
}

func TestLoadMigrate(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Migrate
		wantErr []string
	}{
		{
			name: "defaults",
			env:  map[string]string{},
			want: Migrate{LogLevel: slog.LevelInfo, Postgres: defaultPostgres, LockWait: time.Minute, LockStaleAfter: 2 * time.Minute},
		},
		{
			name: "PG_PORT moves the default URL",
			env:  map[string]string{"PG_PORT": "15432"},
			want: Migrate{LogLevel: slog.LevelInfo, LockWait: time.Minute, LockStaleAfter: 2 * time.Minute, Postgres: Postgres{
				Dialect:    DialectPostgres,
				URL:        "postgres://app:app@localhost:15432/app?sslmode=disable",
				MigrateURL: "postgres://app:app@localhost:15432/app?sslmode=disable",
				User:       "admin",
				MaxConns:   2,
			}},
		},
		{
			name: "Neon: pooled app URL, direct migrate URL",
			env: map[string]string{
				"DATABASE_URL":         "postgres://u:p@ep-x-pooler.neon.tech/db",
				"DATABASE_MIGRATE_URL": "postgres://u:p@ep-x.neon.tech/db",
				"DB_MAX_CONNS":         "5",
				"MIGRATE_LOCK_WAIT":    "30s",
			},
			want: Migrate{LogLevel: slog.LevelInfo, LockWait: 30 * time.Second, LockStaleAfter: 2 * time.Minute, Postgres: Postgres{
				Dialect:    DialectPostgres,
				URL:        "postgres://u:p@ep-x-pooler.neon.tech/db",
				MigrateURL: "postgres://u:p@ep-x.neon.tech/db",
				User:       "admin",
				MaxConns:   5,
			}},
		},
		{
			name: "dsql: region derived from the endpoint",
			env:  map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": "abc123.dsql.ap-northeast-1.on.aws", "DB_USER": "app_rw"},
			want: Migrate{LogLevel: slog.LevelInfo, LockWait: time.Minute, LockStaleAfter: 2 * time.Minute, Postgres: Postgres{
				Dialect:      DialectDSQL,
				URL:          defaultPostgres.URL,
				MigrateURL:   defaultPostgres.URL,
				DSQLEndpoint: "abc123.dsql.ap-northeast-1.on.aws",
				Region:       "ap-northeast-1",
				User:         "app_rw",
				MaxConns:     2,
			}},
		},
		{
			name:    "dsql without endpoint",
			env:     map[string]string{"DB_DIALECT": "dsql"},
			wantErr: []string{"DSQL_ENDPOINT: is required"},
		},
		{
			name:    "dsql with an unparsable endpoint and no AWS_REGION",
			env:     map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": "db.example.com"},
			wantErr: []string{"AWS_REGION: is required"},
		},
		{
			name:    "dsql endpoint with a scheme",
			env:     map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": "https://abc.dsql.us-east-1.on.aws"},
			wantErr: []string{"must be a bare host name"},
		},
		{
			name:    "invalid values are all reported",
			env:     map[string]string{"DB_DIALECT": "mysql", "DB_MAX_CONNS": "0", "MIGRATE_LOCK_WAIT": "soon", "PG_PORT": "x"},
			wantErr: []string{"DB_DIALECT", "DB_MAX_CONNS", "MIGRATE_LOCK_WAIT", "PG_PORT"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadMigrate(mapLookup(tt.env))
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want error, got %+v", got)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tt.want.Dynamo = defaultDynamo // the DynamoDB variables are covered by TestDynamo
			if got != tt.want {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestLoadPostgresTest(t *testing.T) {
	const dsqlHost = "abc123.dsql.ap-northeast-1.on.aws"
	tests := []struct {
		name    string
		env     map[string]string
		want    PostgresTest
		wantErr []string
	}{
		{
			name: "compose: a sibling database named after the project, never the dev database",
			env:  map[string]string{"PG_PORT": "15432", "COMPOSE_PROJECT_NAME": "keyway-wt2"},
			want: PostgresTest{
				Postgres: Postgres{
					Dialect:    DialectPostgres,
					URL:        "postgres://app:app@localhost:15432/app_contracttest_keyway_wt2?sslmode=disable",
					MigrateURL: "postgres://app:app@localhost:15432/app_contracttest_keyway_wt2?sslmode=disable",
					User:       "admin",
					MaxConns:   2,
				},
				AdminURL: "postgres://app:app@localhost:15432/app?sslmode=disable",
				Database: "app_contracttest_keyway_wt2",
			},
		},
		{
			name: "no project at all: the bare suffix",
			env:  map[string]string{"PG_PORT": "15432"},
			want: PostgresTest{
				Postgres: Postgres{
					Dialect:    DialectPostgres,
					URL:        "postgres://app:app@localhost:15432/app_contracttest?sslmode=disable",
					MigrateURL: "postgres://app:app@localhost:15432/app_contracttest?sslmode=disable",
					User:       "admin",
					MaxConns:   2,
				},
				AdminURL: "postgres://app:app@localhost:15432/app?sslmode=disable",
				Database: "app_contracttest",
			},
		},
		{
			name: "Neon: both endpoints move to the test database named after the migrate URL",
			env: map[string]string{
				"DATABASE_URL":         "postgres://u:p@ep-x-pooler.neon.tech/db",
				"DATABASE_MIGRATE_URL": "postgresql://u:p@ep-x.neon.tech/db?sslmode=require",
			},
			want: PostgresTest{
				Postgres: Postgres{
					Dialect:    DialectPostgres,
					URL:        "postgres://u:p@ep-x-pooler.neon.tech/db_contracttest",
					MigrateURL: "postgresql://u:p@ep-x.neon.tech/db_contracttest?sslmode=require",
					User:       "admin",
					MaxConns:   2,
				},
				AdminURL: "postgresql://u:p@ep-x.neon.tech/db?sslmode=require",
				Database: "db_contracttest",
			},
		},
		{
			name:    "a URL without a database",
			env:     map[string]string{"DATABASE_URL": "postgres://u:p@localhost:5432"},
			wantErr: []string{"DATABASE_MIGRATE_URL: must be a postgres:// URL naming a database"},
		},
		{
			name:    "a keyword/value DSN",
			env:     map[string]string{"DATABASE_URL": "host=localhost dbname=app"},
			wantErr: []string{"DATABASE_MIGRATE_URL: must be a postgres:// URL"},
		},
		{
			name:    "dsql without the opt-in",
			env:     map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": dsqlHost},
			wantErr: []string{"DELETE EVERY ROW", "PG_TEST_ALLOW_DSQL=true"},
		},
		{
			name:    "dsql with the opt-in turned off",
			env:     map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": dsqlHost, "PG_TEST_ALLOW_DSQL": "false"},
			wantErr: []string{"PG_TEST_ALLOW_DSQL=true"},
		},
		{
			name:    "a malformed opt-in",
			env:     map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": dsqlHost, "PG_TEST_ALLOW_DSQL": "yes please"},
			wantErr: []string{"PG_TEST_ALLOW_DSQL: \"yes please\" is not a boolean"},
		},
		{
			name: "dsql with the opt-in: the configured cluster as-is",
			env:  map[string]string{"DB_DIALECT": "dsql", "DSQL_ENDPOINT": dsqlHost, "PG_TEST_ALLOW_DSQL": "true"},
			want: PostgresTest{Postgres: Postgres{
				Dialect:      DialectDSQL,
				URL:          defaultPostgres.URL,
				MigrateURL:   defaultPostgres.URL,
				DSQLEndpoint: dsqlHost,
				Region:       "ap-northeast-1",
				User:         "admin",
				MaxConns:     2,
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadPostgresTest(mapLookup(tt.env), "")
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want error, got %+v", got)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestLoadPostgresTestDefaultProject(t *testing.T) {
	got, err := loadPostgresTest(mapLookup(nil), "trial-app")
	if err != nil {
		t.Fatal(err)
	}
	if want := "app_contracttest_trial_app"; got.Database != want {
		t.Errorf("Database = %q, want %q (the checkout directory's name when COMPOSE_PROJECT_NAME is unset)", got.Database, want)
	}
	long, err := loadPostgresTest(mapLookup(map[string]string{"COMPOSE_PROJECT_NAME": strings.Repeat("very-long-project-name-", 4)}), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(long.Database) != maxIdentifier || !strings.HasPrefix(long.Database, "app_contracttest_very_long_project_name_") {
		t.Errorf("Database = %q (%d bytes), want a %d-byte name starting with the project", long.Database, len(long.Database), maxIdentifier)
	}
}
