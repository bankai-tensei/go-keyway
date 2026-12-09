package config

import (
	"log/slog"
	"net/url"
)

// JobMode selects how service code's Enqueue calls are carried out.
type JobMode string

const (
	// JobModeInline runs a job synchronously in the enqueuing process, through
	// the same SQS adapter and dispatcher as the worker
	// (lambdaevent.InlineEnqueuer). Local development; compose has no SQS.
	JobModeInline JobMode = "inline"
	// JobModeSQS sends a job to its SQS queue (jobqueue.SQS), consumed by the
	// worker Lambda.
	JobModeSQS JobMode = "sqs"
)

// Jobs configures job enqueueing. Every entrypoint that builds services
// embeds it, because any service may enqueue a job.
type Jobs struct {
	// Mode is JOB_MODE: inline | sqs. Default: sqs in Lambda, inline
	// elsewhere. inline is rejected in Lambda (a job would run inside the
	// request that enqueued it, without retries).
	Mode JobMode
	// QueueURLPrefix is JOB_QUEUE_URL_PREFIX (sqs only, required there). A
	// job's queue URL is QueueURLPrefix + <job name>; infra/ sets it to
	// https://sqs.<region>.amazonaws.com/<account>/go-keyway-<stage>-job-,
	// so adding a job adds no setting.
	QueueURLPrefix string
}

func (e *env) jobs() Jobs {
	_, inLambda := e.raw("AWS_LAMBDA_RUNTIME_API")
	def := JobModeInline
	if inLambda {
		def = JobModeSQS
	}
	j := Jobs{
		Mode:           JobMode(e.str("JOB_MODE", string(def))),
		QueueURLPrefix: e.str("JOB_QUEUE_URL_PREFIX", ""),
	}
	switch j.Mode {
	case JobModeInline:
		if inLambda {
			e.fail("JOB_MODE", "%q is not allowed in Lambda; use %q (the default there)", j.Mode, JobModeSQS)
		}
	case JobModeSQS:
		u, err := url.Parse(j.QueueURLPrefix)
		switch {
		case j.QueueURLPrefix == "":
			e.fail("JOB_QUEUE_URL_PREFIX", "is required when JOB_MODE=sqs (e.g. https://sqs.ap-northeast-1.amazonaws.com/123456789012/go-keyway-dev-job-)")
		case err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "":
			e.fail("JOB_QUEUE_URL_PREFIX", "%q must be an https URL that becomes a queue URL when the job name is appended", j.QueueURLPrefix)
		}
	default:
		e.fail("JOB_MODE", "%q is not one of inline|sqs", j.Mode)
	}
	return j
}

// Worker is the configuration of cmd/worker (the SQS-triggered Lambda that
// runs jobs). Job handlers call services, so the worker connects to the
// same stores as the API.
type Worker struct {
	// LogLevel is the minimum log level (LOG_LEVEL, default info).
	LogLevel slog.Level
	// Postgres is the database connection (see postgres.go).
	Postgres Postgres
	// Dynamo is the DynamoDB connection (see dynamo.go).
	Dynamo Dynamo
	// Jobs configures how a job handler enqueues further jobs.
	Jobs Jobs
	// Services configures business rules (see services.go).
	Services Services
}

// LoadWorker reads the configuration of cmd/worker from the process
// environment.
func LoadWorker() (Worker, error) {
	lookup, _, err := processEnv()
	if err != nil {
		return Worker{}, err
	}
	return loadWorker(lookup)
}

func loadWorker(lookup LookupFunc) (Worker, error) {
	e := env{lookup: lookup}
	cfg := Worker{
		LogLevel: e.logLevel("LOG_LEVEL", slog.LevelInfo),
		Postgres: loadPostgres(&e),
		Dynamo:   e.dynamo(),
		Jobs:     e.jobs(),
		Services: e.services(),
	}
	return cfg, e.err()
}

// Cron is the configuration of cmd/cron (the Lambda that EventBridge
// Scheduler invokes, or `go run ./cmd/cron <name>` locally).
type Cron struct {
	// LogLevel is the minimum log level (LOG_LEVEL, default info).
	LogLevel slog.Level
	// Postgres is the database connection (see postgres.go).
	Postgres Postgres
	// Dynamo is the DynamoDB connection (see dynamo.go).
	Dynamo Dynamo
	// Jobs configures how a cron handler enqueues jobs.
	Jobs Jobs
	// Services configures business rules (see services.go).
	Services Services
}

// LoadCron reads the configuration of cmd/cron from the process
// environment.
func LoadCron() (Cron, error) {
	lookup, _, err := processEnv()
	if err != nil {
		return Cron{}, err
	}
	return loadCron(lookup)
}

func loadCron(lookup LookupFunc) (Cron, error) {
	e := env{lookup: lookup}
	cfg := Cron{
		LogLevel: e.logLevel("LOG_LEVEL", slog.LevelInfo),
		Postgres: loadPostgres(&e),
		Dynamo:   e.dynamo(),
		Jobs:     e.jobs(),
		Services: e.services(),
	}
	return cfg, e.err()
}
