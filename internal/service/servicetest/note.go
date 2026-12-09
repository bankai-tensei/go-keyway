package servicetest

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// NoteInput returns a valid service.NoteInput for n = 1, 2, ...: every
// field set, nullable fields non-nil for odd n and nil for even n, times not
// normalized (the service normalizes them).
//
// It is THE one place where tests build note inputs: the service test
// (internal/service/note_test.go) and the HTTP test
// (internal/app/note_test.go) both use it. When you add a business
// rule to NoteInput.validate (internal/service/note.go) — an end
// after its start, a well-formed email, a value from a list — change the
// values here so that every n satisfies it, and keep the inputs of
// different n different (the tests tell them apart).
func NoteInput(n int) service.NoteInput {
	in := service.NoteInput{
		Title: fmt.Sprintf("title %d", n),
		Body:  fmt.Sprintf("body %d", n),
	}
	if n%2 == 1 {
		in.PublishedAt = new(Start.Add(time.Duration(n) * time.Hour))
	}
	return in
}

// Note returns a stored note with ID id, for seeding a repository: what
// NoteService.Create stores for NoteInput(n) at Start. Tests of resources that
// reference notes store it (their Seed<R>Refs).
func Note(id uuid.UUID, n int) domain.Note {
	in := NoteInput(n)
	at := domain.NormalizeTime(Start)
	return domain.Note{
		ID:          id,
		Title:       in.Title,
		Body:        in.Body,
		PublishedAt: domain.NormalizeTimePtr(in.PublishedAt),
		CreatedAt:   at,
		UpdatedAt:   at,
	}
}
