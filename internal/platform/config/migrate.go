package config

import (
	"log/slog"
	"time"
)

// Migrate is the configuration of cmd/migrate.
type Migrate struct {
	// LogLevel is the minimum log level (LOG_LEVEL, default info).
	LogLevel slog.Level
	// Postgres is the database to migrate. cmd/migrate connects with
	// Postgres.MigrateURL (dialect postgres) or DSQL_ENDPOINT (dialect dsql).
	Postgres Postgres
	// Dynamo is the DynamoDB connection. `migrate up` creates the tables in
	// DynamoDB Local when it is local; on AWS the tables belong to CDK and
	// are never touched from here.
	Dynamo Dynamo
	// LockWait is how long `migrate up` / `force` wait for another runner's
	// lock before failing (MIGRATE_LOCK_WAIT, Go duration, default 1m).
	LockWait time.Duration
	// LockStaleAfter is how old a lock's last heartbeat must be before
	// another runner takes it over (MIGRATE_LOCK_STALE_AFTER, Go duration,
	// default 2m). A live runner refreshes its lock every LockStaleAfter/4.
	LockStaleAfter time.Duration
}

// LoadMigrate reads the configuration of cmd/migrate from the process
// environment.
func LoadMigrate() (Migrate, error) {
	lookup, _, err := processEnv()
	if err != nil {
		return Migrate{}, err
	}
	return loadMigrate(lookup)
}

func loadMigrate(lookup LookupFunc) (Migrate, error) {
	e := env{lookup: lookup}
	cfg := Migrate{
		LogLevel:       e.logLevel("LOG_LEVEL", slog.LevelInfo),
		Postgres:       loadPostgres(&e),
		Dynamo:         e.dynamo(),
		LockWait:       e.duration("MIGRATE_LOCK_WAIT", time.Minute, time.Second, time.Hour),
		LockStaleAfter: e.duration("MIGRATE_LOCK_STALE_AFTER", 2*time.Minute, 10*time.Second, time.Hour),
	}
	return cfg, e.err()
}

func (e *env) duration(key string, def, minV, maxV time.Duration) time.Duration {
	v, ok := e.raw(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		e.fail(key, "%q is not a Go duration (for example 30s, 2m)", v)
		return def
	}
	if d < minV || d > maxV {
		e.fail(key, "%s is out of range [%s, %s]", d, minV, maxV)
		return def
	}
	return d
}
