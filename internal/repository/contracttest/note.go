package contracttest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// NoteHarness returns the Harness for domain.Note.
// Set ListSettle on the result if the store's List is eventually consistent.
func NoteHarness(repo CRUD[domain.Note], reset func(context.Context) error) Harness[domain.Note] {
	return Harness[domain.Note]{
		Repo:  repo,
		Reset: reset,
		ID:    func(x domain.Note) uuid.UUID { return x.ID },
		New: func(id uuid.UUID, n int) domain.Note {
			at := fixtureTime(n)
			x := domain.Note{
				ID:        id,
				Title:     fmt.Sprintf("title %d", n) + fixtureText,
				Body:      fmt.Sprintf("body %d", n) + fixtureText,
				CreatedAt: at,
				UpdatedAt: at.Add(time.Minute),
			}
			if n%2 == 1 {
				x.PublishedAt = ptr(at.Add(30 * time.Minute))
			}
			return x
		},
		Mutate: func(x domain.Note) domain.Note {
			x.Title += " (edited)"
			x.Body += " (edited)"
			x.PublishedAt = flipTime(x.PublishedAt, x.UpdatedAt)
			x.CreatedAt = x.CreatedAt.Add(-fixtureStep)
			x.UpdatedAt = x.UpdatedAt.Add(fixtureStep)
			return x
		},
	}
}
