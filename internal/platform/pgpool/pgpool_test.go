package pgpool

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/jackc/pgx/v5"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

func TestNewPostgres(t *testing.T) {
	cfg := config.Postgres{
		Dialect:    config.DialectPostgres,
		URL:        "postgres://app:app@localhost:1/app?sslmode=disable",
		MigrateURL: "postgres://app:app@localhost:2/app?sslmode=disable",
		MaxConns:   3,
	}
	pool, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pc := pool.Config()
	if pc.ConnConfig.Port != 1 {
		t.Errorf("app pool port = %d, want 1 (DATABASE_URL)", pc.ConnConfig.Port)
	}
	if pc.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeDescribeExec {
		t.Errorf("DefaultQueryExecMode = %v, want DescribeExec", pc.ConnConfig.DefaultQueryExecMode)
	}
	if pc.MaxConns != 3 || pc.MaxConnLifetime != 55*time.Minute || pc.MaxConnIdleTime != time.Minute {
		t.Errorf("MaxConns=%d MaxConnLifetime=%s MaxConnIdleTime=%s", pc.MaxConns, pc.MaxConnLifetime, pc.MaxConnIdleTime)
	}

	mpool, err := NewForMigrations(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer mpool.Close()
	if got := mpool.Config().ConnConfig.Port; got != 2 {
		t.Errorf("migration pool port = %d, want 2 (DATABASE_MIGRATE_URL)", got)
	}
	if got := mpool.Config().ConnConfig.DefaultQueryExecMode; got != pgx.QueryExecModeDescribeExec {
		t.Errorf("migration pool DefaultQueryExecMode = %v, want DescribeExec", got)
	}
}

// TestDSQLConfig checks the connection parameters and that BeforeConnect
// signs a token of the right kind. It does not connect to DSQL.
func TestDSQLConfig(t *testing.T) {
	creds := aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", ""))
	for _, tt := range []struct {
		user, action string
	}{
		{"admin", "Action=DbConnectAdmin"},
		{"app_rw", "Action=DbConnect&"},
	} {
		t.Run(tt.user, func(t *testing.T) {
			cfg := config.Postgres{Dialect: config.DialectDSQL, DSQLEndpoint: "abc.dsql.ap-northeast-1.on.aws", Region: "ap-northeast-1", User: tt.user}
			pc, err := dsqlPoolConfig(cfg, creds)
			if err != nil {
				t.Fatal(err)
			}
			cc := pc.ConnConfig
			if cc.Host != cfg.DSQLEndpoint || cc.Port != 5432 || cc.Database != "postgres" || cc.User != tt.user {
				t.Errorf("host=%s port=%d db=%s user=%s", cc.Host, cc.Port, cc.Database, cc.User)
			}
			if cc.TLSConfig == nil || cc.TLSConfig.InsecureSkipVerify || cc.TLSConfig.ServerName != cfg.DSQLEndpoint {
				t.Errorf("TLS must be required and verified: %+v", cc.TLSConfig)
			}
			if len(cc.Fallbacks) != 0 {
				t.Errorf("no plaintext fallback allowed, got %d fallbacks", len(cc.Fallbacks))
			}
			c := cc.Copy()
			if err := pc.BeforeConnect(context.Background(), c); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(c.Password, cfg.DSQLEndpoint+"?") || !strings.Contains(c.Password, tt.action) {
				t.Errorf("token %q is not a %s token for %s", c.Password, tt.action, cfg.DSQLEndpoint)
			}
		})
	}
}
