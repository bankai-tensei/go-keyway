// Package config parses environment variables into one struct per
// entrypoint. It is the ONLY package that reads the process environment
// (forbidigo bans os.Getenv/os.LookupEnv elsewhere).
//
// Rules:
//   - One Load<Entrypoint> function per cmd/* binary (LoadAPI, LoadWorker,
//     LoadCron, LoadMigrate), so a binary never fails on a variable only
//     another binary needs.
//   - Every variable has a documented default or is required.
//   - An unset or empty variable takes the default; any other value that
//     does not parse is a startup error. All problems are reported at once.
//   - Variable names match .env.example and compose.yaml.
//   - Outside Lambda, the Load* functions also read the .env of the
//     checkout they run in, so a plain `go test` or `go run ./cmd/...`
//     uses this checkout's database, never another one's (dotenv.go).
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
)

// API is the configuration of cmd/api.
type API struct {
	// Port is the TCP port of the local HTTP server (API_PORT, default 8080).
	// Ignored when running in Lambda.
	Port int
	// LogLevel is the minimum log level (LOG_LEVEL: debug|info|warn|error,
	// default info).
	LogLevel slog.Level
	// MaxBodyBytes caps request body size (API_MAX_BODY_BYTES, default
	// 1048576). Larger bodies get 413.
	MaxBodyBytes int64
	// Postgres is the database connection (see postgres.go).
	Postgres Postgres
	// Dynamo is the DynamoDB connection (see dynamo.go).
	Dynamo Dynamo
	// Jobs configures how services enqueue jobs (see jobs.go).
	Jobs Jobs
	// Services configures business rules (see services.go).
	Services Services
}

// LoadAPI reads the configuration of cmd/api from the process environment
// and, outside Lambda, the checkout's .env (dotenv.go).
func LoadAPI() (API, error) {
	lookup, _, err := processEnv()
	if err != nil {
		return API{}, err
	}
	return loadAPI(lookup)
}

func loadAPI(lookup LookupFunc) (API, error) {
	e := env{lookup: lookup}
	cfg := API{
		Port:         e.intRange("API_PORT", 8080, 1, 65535),
		LogLevel:     e.logLevel("LOG_LEVEL", slog.LevelInfo),
		MaxBodyBytes: int64(e.intRange("API_MAX_BODY_BYTES", 1<<20, 1, 1<<30)),
		Postgres:     loadPostgres(&e),
		Dynamo:       e.dynamo(),
		Jobs:         e.jobs(),
		Services:     e.services(),
	}
	return cfg, e.err()
}

// LookupFunc has the signature of os.LookupEnv. Tests pass a map-backed one.
type LookupFunc func(key string) (string, bool)

// env collects parse errors so that every bad variable is reported at once.
type env struct {
	lookup LookupFunc
	errs   []error
}

func (e *env) err() error { return errors.Join(e.errs...) }

func (e *env) fail(key, format string, args ...any) {
	e.errs = append(e.errs, fmt.Errorf("config: %s: "+format, append([]any{key}, args...)...))
}

// raw returns the trimmed value and whether it is set and non-empty.
func (e *env) raw(key string) (string, bool) {
	v, ok := e.lookup(key)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

func (e *env) intRange(key string, def, minV, maxV int) int {
	v, ok := e.raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		e.fail(key, "%q is not an integer", v)
		return def
	}
	if n < minV || n > maxV {
		e.fail(key, "%d is out of range [%d, %d]", n, minV, maxV)
		return def
	}
	return n
}

func (e *env) logLevel(key string, def slog.Level) slog.Level {
	v, ok := e.raw(key)
	if !ok {
		return def
	}
	switch v {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		e.fail(key, "%q is not one of debug|info|warn|error", v)
		return def
	}
}
