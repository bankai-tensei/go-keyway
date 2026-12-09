// Command infra is the CDK app for go-keyway. Run it through the CDK CLI
// (`npx cdk synth`, `npx cdk deploy`); cdk.json invokes `go run .`.
package main

import (
	"fmt"
	"os"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/jsii-runtime-go"
)

func main() {
	defer jsii.Close()

	app := awscdk.NewApp(nil)

	stage, err := stageFromContext(app)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	ephemeral, err := ephemeralFromContext(app)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	postgres, neonSecret, err := postgresFromContext(app)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	NewKeywayStack(app, StackName(stage), &KeywayStackProps{
		StackProps:     awscdk.StackProps{Env: envFromCDKDefaults()},
		Stage:          stage,
		Ephemeral:      ephemeral,
		Postgres:       postgres,
		NeonSecretName: neonSecret,
	})

	app.Synth(nil)
}

// stageFromContext reads the `stage` context value (`-c stage=prod`),
// falling back to DefaultStage.
func stageFromContext(app awscdk.App) (string, error) {
	v := app.Node().TryGetContext(jsii.String("stage"))
	if v == nil {
		return DefaultStage, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("context value stage must be a string, got %T", v)
	}
	if err := ValidateStage(s); err != nil {
		return "", err
	}
	return s, nil
}

// ephemeralFromContext reads the `ephemeral` context value
// (`-c ephemeral=true` for a throwaway stack whose tables are destroyed
// with it). Default false: tables are retained.
func ephemeralFromContext(app awscdk.App) (bool, error) {
	v := app.Node().TryGetContext(jsii.String("ephemeral"))
	switch v {
	case nil, "false", false:
		return false, nil
	case "true", true:
		return true, nil
	}
	return false, fmt.Errorf("context value ephemeral must be true or false, got %v", v)
}

// postgresFromContext reads the Postgres backend: `-c postgres=dsql`
// (default) or `-c postgres=neon -c neonSecret=<Secrets Manager secret name>`.
func postgresFromContext(app awscdk.App) (PostgresBackend, string, error) {
	backend, secret := PostgresDSQL, ""
	if v := app.Node().TryGetContext(jsii.String("postgres")); v != nil {
		s, ok := v.(string)
		if !ok || (s != string(PostgresDSQL) && s != string(PostgresNeon)) {
			return "", "", fmt.Errorf("context value postgres must be %s or %s, got %v", PostgresDSQL, PostgresNeon, v)
		}
		backend = PostgresBackend(s)
	}
	if v := app.Node().TryGetContext(jsii.String("neonSecret")); v != nil && v != "" {
		s, ok := v.(string)
		if !ok {
			return "", "", fmt.Errorf("context value neonSecret must be a string, got %T", v)
		}
		secret = s
	}
	switch {
	case backend == PostgresNeon && secret == "":
		return "", "", fmt.Errorf("postgres=neon needs -c neonSecret=<name of the Secrets Manager secret with DATABASE_URL and DATABASE_MIGRATE_URL>")
	case backend == PostgresDSQL && secret != "":
		return "", "", fmt.Errorf("neonSecret is only used with -c postgres=neon")
	}
	return backend, secret, nil
}

// envFromCDKDefaults pins the stack to the account/region the CLI resolved
// from the caller's AWS credentials. When either is unknown (e.g. no
// credentials), the stack stays environment-agnostic.
func envFromCDKDefaults() *awscdk.Environment {
	account, region := os.Getenv("CDK_DEFAULT_ACCOUNT"), os.Getenv("CDK_DEFAULT_REGION")
	if account == "" || region == "" {
		return nil
	}
	return &awscdk.Environment{Account: jsii.String(account), Region: jsii.String(region)}
}
