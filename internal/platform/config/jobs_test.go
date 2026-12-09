package config

import (
	"log/slog"
	"strings"
	"testing"
)

// defaultJobs is what (*env).jobs returns outside Lambda with no variables set.
var defaultJobs = Jobs{Mode: JobModeInline}

const testQueuePrefix = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/go-keyway-dev-job-"

func TestJobs(t *testing.T) {
	const lambda = "127.0.0.1:9001"
	tests := []struct {
		name    string
		env     map[string]string
		want    Jobs
		wantErr []string
	}{
		{name: "inline outside Lambda by default", env: map[string]string{}, want: defaultJobs},
		{
			name: "sqs outside Lambda when asked",
			env:  map[string]string{"JOB_MODE": "sqs", "JOB_QUEUE_URL_PREFIX": testQueuePrefix},
			want: Jobs{Mode: JobModeSQS, QueueURLPrefix: testQueuePrefix},
		},
		{
			name: "sqs in Lambda by default",
			env:  map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda, "TABLE_PREFIX": "p", "JOB_QUEUE_URL_PREFIX": testQueuePrefix},
			want: Jobs{Mode: JobModeSQS, QueueURLPrefix: testQueuePrefix},
		},
		{
			name:    "sqs needs the prefix",
			env:     map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda, "TABLE_PREFIX": "p"},
			wantErr: []string{"JOB_QUEUE_URL_PREFIX: is required when JOB_MODE=sqs"},
		},
		{
			name:    "the prefix must be an https URL",
			env:     map[string]string{"JOB_MODE": "sqs", "JOB_QUEUE_URL_PREFIX": "go-keyway-dev-job-"},
			wantErr: []string{"JOB_QUEUE_URL_PREFIX", "must be an https URL"},
		},
		{
			name:    "inline is rejected in Lambda",
			env:     map[string]string{"AWS_LAMBDA_RUNTIME_API": lambda, "TABLE_PREFIX": "p", "JOB_MODE": "inline"},
			wantErr: []string{`JOB_MODE: "inline" is not allowed in Lambda`},
		},
		{
			name:    "unknown mode",
			env:     map[string]string{"JOB_MODE": "kafka"},
			wantErr: []string{`JOB_MODE: "kafka" is not one of inline|sqs`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Each entrypoint that builds services reads the same variables.
			loaders := map[string]func(LookupFunc) (Jobs, error){
				"api":    func(l LookupFunc) (Jobs, error) { c, err := loadAPI(l); return c.Jobs, err },
				"worker": func(l LookupFunc) (Jobs, error) { c, err := loadWorker(l); return c.Jobs, err },
				"cron":   func(l LookupFunc) (Jobs, error) { c, err := loadCron(l); return c.Jobs, err },
			}
			for name, load := range loaders {
				got, err := load(mapLookup(tt.env))
				if len(tt.wantErr) > 0 {
					if err == nil {
						t.Fatalf("%s: want error, got %+v", name, got)
					}
					for _, s := range tt.wantErr {
						if !strings.Contains(err.Error(), s) {
							t.Errorf("%s: error %q does not contain %q", name, err, s)
						}
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if got != tt.want {
					t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
				}
			}
		})
	}
}

func TestLoadWorkerAndCron(t *testing.T) {
	env := map[string]string{"LOG_LEVEL": "warn", "DB_MAX_CONNS": "3"}
	wantPG := defaultPostgres
	wantPG.MaxConns = 3

	w, err := loadWorker(mapLookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Worker{LogLevel: slog.LevelWarn, Postgres: wantPG, Dynamo: defaultDynamo, Jobs: defaultJobs}); w != want {
		t.Errorf("worker: got %+v, want %+v", w, want)
	}
	c, err := loadCron(mapLookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Cron{LogLevel: slog.LevelWarn, Postgres: wantPG, Dynamo: defaultDynamo, Jobs: defaultJobs}); c != want {
		t.Errorf("cron: got %+v, want %+v", c, want)
	}

	// Variables of other entrypoints are not validated.
	other := map[string]string{"API_PORT": "nope", "API_MAX_BODY_BYTES": "x", "MIGRATE_LOCK_WAIT": "soon"}
	if _, err := loadWorker(mapLookup(other)); err != nil {
		t.Errorf("worker validated another entrypoint's variable: %v", err)
	}
	if _, err := loadCron(mapLookup(other)); err != nil {
		t.Errorf("cron validated another entrypoint's variable: %v", err)
	}
	// Problems are all reported at once.
	_, err = loadWorker(mapLookup(map[string]string{"LOG_LEVEL": "loud", "DB_DIALECT": "mysql", "JOB_MODE": "x"}))
	for _, s := range []string{"LOG_LEVEL", "DB_DIALECT", "JOB_MODE"} {
		if err == nil || !strings.Contains(err.Error(), s) {
			t.Errorf("worker error %v does not mention %s", err, s)
		}
	}
}

func TestMigrateIgnoresJobVariables(t *testing.T) {
	if _, err := loadMigrate(mapLookup(map[string]string{"JOB_MODE": "bogus", "API_PORT": "x"})); err != nil {
		t.Errorf("migrate validated another entrypoint's variable: %v", err)
	}
}
