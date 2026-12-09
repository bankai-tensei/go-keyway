package contracttest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// BookmarkHarness returns the Harness for domain.Bookmark.
// Set ListSettle on the result if the store's List is eventually consistent.
func BookmarkHarness(repo CRUD[domain.Bookmark], reset func(context.Context) error) Harness[domain.Bookmark] {
	return Harness[domain.Bookmark]{
		Repo:  repo,
		Reset: reset,
		ID:    func(x domain.Bookmark) uuid.UUID { return x.ID },
		New: func(id uuid.UUID, n int) domain.Bookmark {
			at := fixtureTime(n)
			x := domain.Bookmark{
				ID:        id,
				URL:       fmt.Sprintf("url %d", n) + fixtureText,
				Title:     fmt.Sprintf("title %d", n) + fixtureText,
				Archived:  n%4 < 2,
				CreatedAt: at,
				UpdatedAt: at.Add(time.Minute),
			}
			if n%2 == 1 {
				x.ReadAt = ptr(at.Add(30 * time.Minute))
			}
			return x
		},
		Mutate: func(x domain.Bookmark) domain.Bookmark {
			x.URL += " (edited)"
			x.Title += " (edited)"
			x.Archived = !x.Archived
			x.ReadAt = flipTime(x.ReadAt, x.UpdatedAt)
			x.CreatedAt = x.CreatedAt.Add(-fixtureStep)
			x.UpdatedAt = x.UpdatedAt.Add(fixtureStep)
			return x
		},
	}
}
