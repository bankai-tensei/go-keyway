package cron

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/service"
)

// Cleanup handles the cleanup cron (registered in internal/app/cron.go,
// scheduled in infra/stack.go). Keep it thin: call one method of svc with
// ev.ScheduledTime (not the current time, so a retry does the same work)
// and return its error. An error makes Lambda run it again (up to 2 more
// times, then the run goes to the cron DLQ), so that method must be
// idempotent.
func Cleanup(svc *service.NoteService) Handler {
	return func(ctx context.Context, ev Event) error {
		return svc.DeleteExpired(ctx, ev.ScheduledTime)
	}
}
