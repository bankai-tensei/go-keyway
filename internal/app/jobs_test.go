package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/handler/cron"
	"github.com/bankai-tensei/go-keyway/internal/handler/job"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// testStores is the store configuration of the tests below: valid, local,
// never reached (connections are lazy).
func testStores() (config.Postgres, config.Dynamo) {
	c := testConfig()
	return c.Postgres, c.Dynamo
}

// echoJob is a test-only job.
type echoJob struct {
	ItemID string `json:"item_id"`
}

func (echoJob) JobName() string { return "echo" }

// TestInlineJobEndToEnd enqueues through the real inline enqueuer and
// registry, wired the way newCore wires them (registry, then enqueuer, then
// handlers), and checks that the job runs with its decoded payload and the
// enqueuing request's ID, and that a failing job does not fail Enqueue.
func TestInlineJobEndToEnd(t *testing.T) {
	var logs bytes.Buffer
	log := logger.New(&logs, slog.LevelDebug)
	jobs := job.NewRegistry()
	enq, check, err := newJobEnqueuer(config.Jobs{Mode: config.JobModeInline}, aws.Config{}, jobs, log)
	if err != nil {
		t.Fatal(err)
	}

	type got struct {
		payload   echoJob
		requestID string
	}
	var runs []got
	job.Register(jobs, func(ctx context.Context, p echoJob) error {
		runs = append(runs, got{p, logger.RequestID(ctx)})
		if p.ItemID == "bad" {
			return errors.New("index unavailable")
		}
		return nil
	})
	if err := errors.Join(jobs.Err(), check(jobs.Names())); err != nil {
		t.Fatal(err)
	}

	ctx := logger.WithRequestID(t.Context(), "req-42")
	if err := enq.Enqueue(ctx, echoJob{ItemID: "n1"}); err != nil {
		t.Fatal(err)
	}
	if err := enq.Enqueue(ctx, echoJob{ItemID: "bad"}); err != nil {
		t.Fatalf("a failing inline job must not fail Enqueue: %v", err)
	}
	want := []got{{echoJob{"n1"}, "req-42"}, {echoJob{"bad"}, "req-42"}}
	if !slices.Equal(runs, want) {
		t.Errorf("runs = %+v, want %+v", runs, want)
	}
	if !strings.Contains(logs.String(), "inline job failed") {
		t.Errorf("failure not logged:\n%s", logs.String())
	}
}

func TestSQSModeChecksQueuesOfRegisteredJobs(t *testing.T) {
	jobs := job.NewRegistry()
	job.Register(jobs, func(context.Context, echoJob) error { return nil })
	cfg := config.Jobs{Mode: config.JobModeSQS, QueueURLPrefix: "https://sqs.ap-northeast-1.amazonaws.com/123456789012/" + strings.Repeat("x", 80) + "-"}
	_, check, err := newJobEnqueuer(cfg, aws.Config{Region: "ap-northeast-1"}, jobs, logger.New(&bytes.Buffer{}, slog.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}
	if err := check(jobs.Names()); err == nil {
		t.Error("check accepted a queue name over 80 characters")
	}
	cfg.QueueURLPrefix = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/go-keyway-dev-job-"
	_, check, _ = newJobEnqueuer(cfg, aws.Config{Region: "ap-northeast-1"}, jobs, logger.New(&bytes.Buffer{}, slog.LevelInfo))
	if err := check(jobs.Names()); err != nil {
		t.Error(err)
	}
}

func TestNewWorker(t *testing.T) {
	pgCfg, dynamoCfg := testStores()
	for _, jobs := range []config.Jobs{
		{Mode: config.JobModeInline},
		{Mode: config.JobModeSQS, QueueURLPrefix: "https://sqs.ap-northeast-1.amazonaws.com/123456789012/go-keyway-dev-job-"},
	} {
		t.Run(string(jobs.Mode), func(t *testing.T) {
			dispatch, cleanup, err := NewWorker(t.Context(), config.Worker{LogLevel: slog.LevelInfo, Postgres: pgCfg, Dynamo: dynamoCfg, Jobs: jobs}, logger.New(&bytes.Buffer{}, slog.LevelInfo))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cleanup(t.Context()) }()
			if err := dispatch(t.Context(), "no_such_job", []byte(`{}`)); !errors.Is(err, job.ErrUnknownJob) {
				t.Errorf("dispatch of an unknown job = %v, want ErrUnknownJob", err)
			}
		})
	}
}

func TestNewCron(t *testing.T) {
	pgCfg, dynamoCfg := testStores()
	dispatch, cleanup, err := NewCron(t.Context(), config.Cron{LogLevel: slog.LevelInfo, Postgres: pgCfg, Dynamo: dynamoCfg, Jobs: config.Jobs{Mode: config.JobModeInline}}, logger.New(&bytes.Buffer{}, slog.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cleanup(t.Context()) }()
	if err := dispatch(t.Context(), "no_such_cron", time.Now()); !errors.Is(err, cron.ErrUnknownCron) {
		t.Errorf("dispatch of an unknown cron = %v, want ErrUnknownCron", err)
	}
}

// infraNames returns the first string argument of every `k.<method>("name"`
// call in infra/stack.go (code lines only, not comments).
func infraNames(t *testing.T, method string) []string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "infra", "stack.go"))
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*k\.` + method + `\("([^"]*)"`)
	names := []string{}
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	return names
}

// registeredJobs returns the names registerJobs registers.
func registeredJobs() []string {
	r := job.NewRegistry()
	registerJobs(r, handler.Deps{})
	return r.Names()
}

// TestJobsMatchInfra: every job registered in registerJobs has a queue in
// infra/stack.go (k.addJob), and every queue has a handler. A job missing
// from either side would never run (no queue) or never be consumed (no
// handler). `go run ./tools/gen job` adds both lines.
func TestJobsMatchInfra(t *testing.T) {
	if got, want := infraNames(t, "addJob"), registeredJobs(); !slices.Equal(got, want) {
		t.Errorf("infra/stack.go k.addJob names %v != jobs registered in internal/app/jobs.go %v", got, want)
	}
}

// TestCronsMatchInfra: every cron registered in registerCrons has a
// schedule in infra/stack.go (k.addCron), and every schedule names a
// registered cron (an unknown name would fail every invocation).
func TestCronsMatchInfra(t *testing.T) {
	r := newCronRegistry(handler.Deps{})
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if got, want := infraNames(t, "addCron"), r.Names(); !slices.Equal(got, want) {
		t.Errorf("infra/stack.go k.addCron names %v != crons registered in internal/app/cron.go %v", got, want)
	}
}
