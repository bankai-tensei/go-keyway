// Package notify is a helper in another package that enqueues: calling it
// inside Run is reported through an analysis fact.
package notify

import (
	"context"

	"example.com/app/internal/domain"
)

// enqueuer is not service.JobEnqueuer, but has the same method, so it
// implements it and its Enqueue counts.
type enqueuer interface {
	Enqueue(ctx context.Context, p domain.JobPayload) error
}

func NoteChanged(ctx context.Context, jobs enqueuer, n domain.Note) error { // want NoteChanged:"enqueues: notify.NoteChanged → notify.enqueuer.Enqueue"
	return jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: n.ID})
}

// Later only builds a closure: calling Later does not enqueue. (Calling the
// returned closure inside Run is a known false negative.)
func Later(jobs enqueuer, n domain.Note) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		return jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: n.ID})
	}
}
