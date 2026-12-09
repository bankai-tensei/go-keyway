package pgpool

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dsql/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bankai-tensei/go-keyway/internal/platform/awsclient"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

// Verified on AWS (2026-12-03): connecting as admin with
// GenerateDBConnectAdminAuthToken. UNVERIFIED: a custom role
// (GenerateDbConnectAuthToken, dsql:DbConnect).

// dsqlAdminUser is the built-in DSQL role that signs admin tokens.
const dsqlAdminUser = "admin"

// tokenFunc signs a DSQL IAM auth token.
type tokenFunc func(ctx context.Context, endpoint, region string, creds aws.CredentialsProvider, optFns ...func(*auth.TokenOptions)) (string, error)

// tokenFor picks the signer for the role: admin → dsql:DbConnectAdmin,
// any other role → dsql:DbConnect.
func tokenFor(user string) tokenFunc {
	if user == dsqlAdminUser {
		return auth.GenerateDBConnectAdminAuthToken
	}
	return auth.GenerateDbConnectAuthToken
}

// dsqlConfig connects to database postgres on DSQL_ENDPOINT:5432 over
// verified TLS, signing a fresh IAM token for every new connection
// (tokens are only checked at connect time, so a long-lived pool never
// needs to refresh them otherwise).
func dsqlConfig(ctx context.Context, cfg config.Postgres) (*pgxpool.Config, error) {
	// Only the credentials are used: the token is signed for cfg.Region
	// explicitly.
	awsCfg, err := awsclient.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	return dsqlPoolConfig(cfg, awsCfg.Credentials)
}

func dsqlPoolConfig(cfg config.Postgres, creds aws.CredentialsProvider) (*pgxpool.Config, error) {
	pc, err := pgxpool.ParseConfig(fmt.Sprintf(
		"host=%s port=5432 user=%s dbname=postgres sslmode=verify-full",
		cfg.DSQLEndpoint, cfg.User))
	if err != nil {
		return nil, err
	}
	sign := tokenFor(cfg.User)
	pc.BeforeConnect = func(ctx context.Context, cc *pgx.ConnConfig) error {
		token, err := sign(ctx, cfg.DSQLEndpoint, cfg.Region, creds)
		if err != nil {
			return fmt.Errorf("pgpool: sign DSQL token for %s: %w", cfg.User, err)
		}
		cc.Password = token
		return nil
	}
	return pc, nil
}
