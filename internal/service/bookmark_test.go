package service_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

func newTestBookmarkService() (*service.BookmarkService, *servicetest.Clock, *countingTx) {
	repo := memory.New(func(x domain.Bookmark) uuid.UUID { return x.ID })
	clock, tx := servicetest.NewClock(), &countingTx{}
	return service.NewBookmarkService(repo, tx, clock.Now, servicetest.IDs()), clock, tx
}

// wantBookmark is the entity the service must build from in.
func wantBookmark(id uuid.UUID, in service.BookmarkInput, createdAt, updatedAt time.Time) domain.Bookmark {
	return domain.Bookmark{
		ID:        id,
		URL:       in.URL,
		Title:     in.Title,
		Archived:  in.Archived,
		ReadAt:    domain.NormalizeTimePtr(in.ReadAt),
		CreatedAt: domain.NormalizeTime(createdAt),
		UpdatedAt: domain.NormalizeTime(updatedAt),
	}
}

func assertBookmark(t *testing.T, got, want domain.Bookmark) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestBookmarkService_CreateGet(t *testing.T) {
	svc, clock, tx := newTestBookmarkService()
	in := servicetest.BookmarkInput(1)
	created, err := svc.Create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if tx.runs != 1 {
		t.Errorf("Create ran %d transactions, want 1", tx.runs)
	}
	want := wantBookmark(servicetest.ID(1), in, clock.Now(), clock.Now())
	assertBookmark(t, created, want)
	got, err := svc.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertBookmark(t, got, want)

	_, err = svc.Get(t.Context(), servicetest.ID(99))
	wantErr(t, err, domain.ErrNotFound)
}

func TestBookmarkService_Update(t *testing.T) {
	svc, clock, tx := newTestBookmarkService()
	created, err := svc.Create(t.Context(), servicetest.BookmarkInput(1))
	if err != nil {
		t.Fatal(err)
	}
	createdAt := clock.Now()
	clock.Advance(time.Hour)
	tx.runs = 0 // Create ran one
	in := servicetest.BookmarkInput(2)
	updated, err := svc.Update(t.Context(), created.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	want := wantBookmark(created.ID, in, createdAt, clock.Now())
	assertBookmark(t, updated, want)
	got, err := svc.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertBookmark(t, got, want)
	if tx.runs != 1 {
		t.Errorf("Update ran %d transactions, want 1", tx.runs)
	}

	_, err = svc.Update(t.Context(), servicetest.ID(99), in)
	wantErr(t, err, domain.ErrNotFound)
}

// Times whose UTC year is outside 1..9999 cannot be returned as JSON or
// stored by every repository: Create and Update reject them with the
// field's JSON pointer and store nothing.
func TestBookmarkService_TimeOutOfRange(t *testing.T) {
	for _, v := range outOfRangeTimes {
		for _, tt := range []struct {
			field string
			set   func(*service.BookmarkInput)
		}{
			{"/read_at", func(in *service.BookmarkInput) { in.ReadAt = &v }},
		} {
			svc, _, _ := newTestBookmarkService()
			created, err := svc.Create(t.Context(), servicetest.BookmarkInput(1))
			if err != nil {
				t.Fatal(err)
			}
			in := servicetest.BookmarkInput(1)
			tt.set(&in)
			_, err = svc.Create(t.Context(), in)
			wantFieldError(t, err, tt.field)
			_, err = svc.Update(t.Context(), created.ID, in)
			wantFieldError(t, err, tt.field)
			got, err := svc.Get(t.Context(), created.ID)
			if err != nil {
				t.Fatal(err)
			}
			assertBookmark(t, got, created)
		}
	}
}

func TestBookmarkService_Delete(t *testing.T) {
	svc, _, _ := newTestBookmarkService()
	created, err := svc.Create(t.Context(), servicetest.BookmarkInput(1))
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

func TestBookmarkService_List(t *testing.T) {
	svc, _, _ := newTestBookmarkService()
	const total = domain.DefaultLimit + 1
	for n := 1; n <= total; n++ {
		if _, err := svc.Create(t.Context(), servicetest.BookmarkInput(n)); err != nil {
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
