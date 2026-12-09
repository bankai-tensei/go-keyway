package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

// TestCron_Cleanup dispatches the cleanup cron through the registry, as
// cmd/cron does: the handler passes the invocation's scheduled time to the
// service, which deletes with cut-off scheduled time − NOTES_RETENTION.
func TestCron_Cleanup(t *testing.T) {
	const retention = 720 * time.Hour
	index := servicetest.NewNoteIndex()
	var cutoffs []time.Time
	index.DeleteNotes = func(_ context.Context, cutoff time.Time, _ int) (int64, error) {
		cutoffs = append(cutoffs, cutoff)
		return 0, nil
	}
	notes := memory.New(func(x domain.Note) uuid.UUID { return x.ID })
	svc := service.NewNoteService(notes, service.NoTx{}, servicetest.NewClock().Now, servicetest.IDs(),
		&servicetest.Jobs{}, index, retention, slog.New(slog.DiscardHandler))
	r := newCronRegistry(handler.Deps{NoteService: svc})
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}

	scheduled := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	if err := r.Dispatch(t.Context(), "cleanup", scheduled); err != nil {
		t.Fatal(err)
	}
	if want := scheduled.Add(-retention); len(cutoffs) != 1 || !cutoffs[0].Equal(want) {
		t.Fatalf("cutoffs = %v, want [%v]", cutoffs, want)
	}
}
