package app

import (
	"fmt"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/handler/job"
	"github.com/bankai-tensei/go-keyway/internal/platform/awsclient"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// registerJobs registers the handler of every job. It is the only list of
// jobs in the application: the worker dispatches with it, the enqueuer
// rejects jobs missing from it, and TestJobsMatchInfra checks that
// infra/stack.go creates a queue for exactly these jobs.
//
// One line per job, appended above the marker by `go run ./tools/gen job`:
//
//	job.Register(r, job.IndexNote(s.NoteService))
func registerJobs(r *job.Registry, s handler.Deps) {
	job.Register(r, job.IndexNote(s.NoteService))
	// gen:insert:app-jobs
}

// newJobEnqueuer returns the enqueuer for cfg.Mode, and a check to run once
// every job is registered.
func newJobEnqueuer(cfg config.Jobs, awsCfg aws.Config, jobs *job.Registry, log *slog.Logger) (service.JobEnqueuer, func(names []string) error, error) {
	switch cfg.Mode {
	case config.JobModeInline:
		enq := lambdaevent.NewInlineEnqueuer(jobs.Dispatch, jobs.Has, log)
		return enq, func([]string) error { return nil }, nil
	case config.JobModeSQS:
		enq := jobqueue.NewSQS(awsclient.NewSQS(awsCfg), cfg.QueueURLPrefix, jobs.Has)
		return enq, enq.Check, nil
	default:
		return nil, nil, fmt.Errorf("app: unknown job mode %q", cfg.Mode)
	}
}
