package app

import (
	"context"
	"log/slog"

	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

// NewWorker builds the job dispatcher of cmd/worker: dispatch runs the job
// named name with its JSON payload (see (*job.Registry).Dispatch). It is
// transport-neutral; cmd/worker serves it with lambdaevent.StartSQS.
func NewWorker(ctx context.Context, cfg config.Worker, log *slog.Logger) (dispatch func(ctx context.Context, name string, body []byte) error, cleanup Cleanup, err error) {
	c, cleanup, err := newCore(ctx, cfg.Postgres, cfg.Dynamo, cfg.Jobs, cfg.Services, log)
	if err != nil {
		return nil, nil, err
	}
	return c.jobs.Dispatch, cleanup, nil
}
