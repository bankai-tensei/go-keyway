package servicetest

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// BookmarkInput returns a valid service.BookmarkInput for n = 1, 2, ...: every
// field set, nullable fields non-nil for odd n and nil for even n, times not
// normalized (the service normalizes them).
//
// It is THE one place where tests build bookmark inputs: the service test
// (internal/service/bookmark_test.go) and the HTTP test
// (internal/app/bookmark_test.go) both use it. When you add a business
// rule to BookmarkInput.validate (internal/service/bookmark.go) — an end
// after its start, a well-formed email, a value from a list — change the
// values here so that every n satisfies it, and keep the inputs of
// different n different (the tests tell them apart).
func BookmarkInput(n int) service.BookmarkInput {
	in := service.BookmarkInput{
		URL:      fmt.Sprintf("url %d", n),
		Title:    fmt.Sprintf("title %d", n),
		Archived: n%2 == 1,
	}
	if n%2 == 1 {
		in.ReadAt = new(Start.Add(time.Duration(n) * time.Hour))
	}
	return in
}

// Bookmark returns a stored bookmark with ID id, for seeding a repository: what
// BookmarkService.Create stores for BookmarkInput(n) at Start. Tests of resources that
// reference bookmarks store it (their Seed<R>Refs).
func Bookmark(id uuid.UUID, n int) domain.Bookmark {
	in := BookmarkInput(n)
	at := domain.NormalizeTime(Start)
	return domain.Bookmark{
		ID:        id,
		URL:       in.URL,
		Title:     in.Title,
		Archived:  in.Archived,
		ReadAt:    domain.NormalizeTimePtr(in.ReadAt),
		CreatedAt: at,
		UpdatedAt: at,
	}
}
