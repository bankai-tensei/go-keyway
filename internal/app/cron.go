package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/handler/cron"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
)

// NewCron builds the cron dispatcher of cmd/cron: dispatch runs the cron
// named name for scheduledTime (see (*cron.Registry).Dispatch). It is
// transport-neutral; cmd/cron serves it with lambdaevent.StartScheduler, or
// runs one cron locally.
func NewCron(ctx context.Context, cfg config.Cron, log *slog.Logger) (dispatch func(ctx context.Context, name string, scheduledTime time.Time) error, cleanup Cleanup, err error) {
	c, cleanup, err := newCore(ctx, cfg.Postgres, cfg.Dynamo, cfg.Jobs, cfg.Services, log)
	if err != nil {
		return nil, nil, err
	}
	crons := newCronRegistry(c.services)
	if err := crons.Err(); err != nil {
		_ = cleanup(ctx)
		return nil, nil, fmt.Errorf("app: cron registration: %w", err)
	}
	return crons.Dispatch, cleanup, nil
}

// newCronRegistry returns the registry with every cron registered.
func newCronRegistry(s handler.Deps) *cron.Registry {
	r := cron.NewRegistry()
	registerCrons(r, s)
	return r
}

// registerCrons registers the handler of every cron under its name. It is
// the only list of crons in the application: TestCronsMatchInfra checks
// that infra/stack.go schedules exactly these names.
//
// One line per cron, appended above the marker by `go run ./tools/gen cron`:
//
//	r.Register("cleanup", cron.Cleanup(s.NoteService))
func registerCrons(r *cron.Registry, s handler.Deps) {
	r.Register("cleanup", cron.Cleanup(s.NoteService))
	// gen:insert:app-crons
}
