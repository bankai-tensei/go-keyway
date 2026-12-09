package service_test

import (
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

func newTestNoteService() (*service.NoteService, *servicetest.Clock, *countingTx) {
	repo := memory.New(func(x domain.Note) uuid.UUID { return x.ID })
	clock, tx := servicetest.NewClock(), &countingTx{}
	return service.NewNoteService(repo, tx, clock.Now, servicetest.IDs(), &servicetest.Jobs{}, servicetest.NewNoteIndex(), 0, slog.New(slog.DiscardHandler)), clock, tx
}

// wantNote is the entity the service must build from in.
func wantNote(id uuid.UUID, in service.NoteInput, createdAt, updatedAt time.Time) domain.Note {
	return domain.Note{
		ID:          id,
		Title:       in.Title,
		Body:        in.Body,
		PublishedAt: domain.NormalizeTimePtr(in.PublishedAt),
		CreatedAt:   domain.NormalizeTime(createdAt),
		UpdatedAt:   domain.NormalizeTime(updatedAt),
	}
}

func assertNote(t *testing.T, got, want domain.Note) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestNoteService_CreateGet(t *testing.T) {
	svc, clock, tx := newTestNoteService()
	in := servicetest.NoteInput(1)
	created, err := svc.Create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if tx.runs != 1 {
		t.Errorf("Create ran %d transactions, want 1", tx.runs)
	}
	want := wantNote(servicetest.ID(1), in, clock.Now(), clock.Now())
	assertNote(t, created, want)
	got, err := svc.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNote(t, got, want)

	_, err = svc.Get(t.Context(), servicetest.ID(99))
	wantErr(t, err, domain.ErrNotFound)
}

func TestNoteService_Update(t *testing.T) {
	svc, clock, tx := newTestNoteService()
	created, err := svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	createdAt := clock.Now()
	clock.Advance(time.Hour)
	tx.runs = 0 // Create ran one
	in := servicetest.NoteInput(2)
	updated, err := svc.Update(t.Context(), created.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	want := wantNote(created.ID, in, createdAt, clock.Now())
	assertNote(t, updated, want)
	got, err := svc.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNote(t, got, want)
	if tx.runs != 1 {
		t.Errorf("Update ran %d transactions, want 1", tx.runs)
	}

	_, err = svc.Update(t.Context(), servicetest.ID(99), in)
	wantErr(t, err, domain.ErrNotFound)
}

// Times whose UTC year is outside 1..9999 cannot be returned as JSON or
// stored by every repository: Create and Update reject them with the
// field's JSON pointer and store nothing.
func TestNoteService_TimeOutOfRange(t *testing.T) {
	for _, v := range outOfRangeTimes {
		for _, tt := range []struct {
			field string
			set   func(*service.NoteInput)
		}{
			{"/published_at", func(in *service.NoteInput) { in.PublishedAt = &v }},
		} {
			svc, _, _ := newTestNoteService()
			created, err := svc.Create(t.Context(), servicetest.NoteInput(1))
			if err != nil {
				t.Fatal(err)
			}
			in := servicetest.NoteInput(1)
			tt.set(&in)
			_, err = svc.Create(t.Context(), in)
			wantFieldError(t, err, tt.field)
			_, err = svc.Update(t.Context(), created.ID, in)
			wantFieldError(t, err, tt.field)
			got, err := svc.Get(t.Context(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertNote(t, got, created)
		}
	}
}

func TestNoteService_Delete(t *testing.T) {
	svc, _, _ := newTestNoteService()
	created, err := svc.Create(t.Context(), servicetest.NoteInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(t.Context(), created.ID); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Get(t.Context(), created.ID)
	wantErr(t, err, domain.ErrNotFound)
	wantErr(t, svc.Delete(t.Context(), created.ID), domain.ErrNotFound)
}

func TestNoteService_List(t *testing.T) {
	svc, _, _ := newTestNoteService()
	const total = domain.DefaultLimit + 1
	for n := 1; n <= total; n++ {
		if _, err := svc.Create(t.Context(), servicetest.NoteInput(n)); err != nil {
			t.Fatal(err)
		}
	}

	// Limit 0 means domain.DefaultLimit.
	page, err := svc.List(t.Context(), domain.ListParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != domain.DefaultLimit || page.Items[0].ID != servicetest.ID(total) || page.NextCursor == "" {
		t.Fatalf("default page: %d items, first %s, cursor %q", len(page.Items), page.Items[0].ID, page.NextCursor)
	}

	// Paging walks every item exactly once, newest first.
	var ids []uuid.UUID
	p := domain.ListParams{Limit: 8}
	for {
		page, err := svc.List(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range page.Items {
			ids = append(ids, x.ID)
		}
		if page.NextCursor == "" {
			break
		}
		p.Cursor = page.NextCursor
	}
	if len(ids) != total {
		t.Fatalf("paged %d items, want %d", len(ids), total)
	}
	for i, id := range ids {
		if want := servicetest.ID(total - i); id != want {
			t.Fatalf("item %d = %s, want %s", i, id, want)
		}
	}

	for _, limit := range []int{-1, domain.MaxLimit + 1} {
		_, err := svc.List(t.Context(), domain.ListParams{Limit: limit})
		wantErr(t, err, domain.ErrInvalidArgument)
	}
	_, err = svc.List(t.Context(), domain.ListParams{Cursor: "not-a-cursor"})
	wantErr(t, err, domain.ErrInvalidCursor)
}
