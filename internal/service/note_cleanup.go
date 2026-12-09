package service

// The cleanup cron: NoteService deletes notes older than the retention
// period (NOTES_RETENTION, config.Services; 0 keeps them forever), in
// batches. This file is the hand-written part of notes beyond the generated
// CRUD (docs/agents/jobs-cron.md, docs/agents/extending.md).

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

const (
	// NoteCleanupBatchSize is the number of notes deleted per transaction.
	// With their index rows that is at most 1,000 rows, well inside Aurora
	// DSQL's 3,000 rows (and 10 MiB) per transaction.
	NoteCleanupBatchSize = 500
	// NoteCleanupBudget bounds one run: after it, DeleteExpired stops
	// between batches, logs that work remains and succeeds; the next run
	// (an hour later) continues. It is well inside the cron Lambda's
	// timeout (cronTimeout = 5 minutes in infra/stack.go), so a run is never
	// killed mid-loop. Measured with the injected Clock.
	NoteCleanupBudget = 2 * time.Minute
)

// DeleteExpired deletes every note created before scheduledTime minus the
// retention period (strictly before: a note created exactly at the cut-off
// is kept), together with its index row. It is the cleanup cron
// (internal/handler/cron); scheduledTime is the invocation's scheduled time,
// so a retried invocation computes the same cut-off.
//
// It deletes NoteCleanupBatchSize notes per transaction and loops until a
// batch comes back short or NoteCleanupBudget is used up. It is idempotent
// and safe to run concurrently with itself and with API traffic: each batch
// is one transaction re-selecting what is still expired, and a conflict
// (40001) is retried by the TxRunner. A retention of 0 deletes nothing.
func (s *NoteService) DeleteExpired(ctx context.Context, scheduledTime time.Time) error {
	if s.retention <= 0 {
		s.log.InfoContext(ctx, "notes cleanup skipped: NOTES_RETENTION is 0 (keep notes forever)")
		return nil
	}
	cutoff := domain.NormalizeTime(scheduledTime.Add(-s.retention))
	start := s.clock()
	var deleted int64
	batches := 0
	remains := false
	for {
		var n int64
		err := s.tx.Run(ctx, func(ctx context.Context) error {
			var err error
			n, err = s.index.DeleteNotesCreatedBefore(ctx, cutoff, NoteCleanupBatchSize)
			return err
		})
		if err != nil {
			return fmt.Errorf("notes cleanup: batch %d (after deleting %d notes created before %s): %w",
				batches+1, deleted, cutoff.Format(time.RFC3339), err)
		}
		batches++
		deleted += n
		if n < NoteCleanupBatchSize {
			break
		}
		if s.clock().Sub(start) >= NoteCleanupBudget {
			remains = true
			break
		}
	}
	attrs := []any{
		slog.Time("cutoff", cutoff), slog.Duration("retention", s.retention),
		slog.Int64("deleted", deleted), slog.Int("batches", batches), slog.Bool("work_remains", remains),
	}
	if remains {
		s.log.WarnContext(ctx, "notes cleanup stopped at its time budget; the next run continues", attrs...)
		return nil
	}
	s.log.InfoContext(ctx, "notes cleanup done", attrs...)
	return nil
}
