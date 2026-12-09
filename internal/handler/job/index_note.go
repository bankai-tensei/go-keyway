package job

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// IndexNote handles domain.IndexNoteJob (registered in internal/app/jobs.go).
// Keep it thin: call one method of svc and return its error. An error makes
// the message be redelivered (then dead-lettered), so that method must be
// idempotent.
func IndexNote(svc *service.NoteService) func(context.Context, domain.IndexNoteJob) error {
	return func(ctx context.Context, p domain.IndexNoteJob) error {
		return svc.Index(ctx, p.NoteID)
	}
}
