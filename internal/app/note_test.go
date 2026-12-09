package app

import (
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

func newNoteTestAPI(t *testing.T) (*testAPI, *servicetest.Clock) {
	t.Helper()
	clock := servicetest.NewClock()
	repo := memory.New(func(x domain.Note) uuid.UUID { return x.ID })
	svc := service.NewNoteService(repo, service.NoTx{}, clock.Now, servicetest.IDs(), &servicetest.Jobs{}, servicetest.NewNoteIndex(), 0, slog.New(slog.DiscardHandler))
	return newTestAPI(t, handler.Deps{NoteService: svc}), clock
}

// testNoteInput is the request body of servicetest.NoteInput(n), the one
// place where valid note inputs are built (shared with the service test).
func testNoteInput(n int) api.NoteInput {
	in := servicetest.NoteInput(n)
	return api.NoteInput{
		Title:       in.Title,
		Body:        in.Body,
		PublishedAt: in.PublishedAt,
	}
}

// wantNote is the response body the API must return for in.
func wantNote(id uuid.UUID, in api.NoteInput, createdAt, updatedAt time.Time) api.Note {
	return api.Note{
		ID:          id,
		Title:       in.Title,
		Body:        in.Body,
		PublishedAt: domain.NormalizeTimePtr(in.PublishedAt),
		CreatedAt:   domain.NormalizeTime(createdAt),
		UpdatedAt:   domain.NormalizeTime(updatedAt),
	}
}

func TestNoteAPI_CRUD(t *testing.T) {
	a, clock := newNoteTestAPI(t)
	createdAt := clock.Now()

	// Create, then get.
	in := testNoteInput(1)
	want := wantNote(servicetest.ID(1), in, createdAt, createdAt)
	got := expectJSON[api.Note](t, a.do(t, http.MethodPost, "/notes", in), http.StatusCreated)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("POST /notes = %+v, want %+v", got, want)
	}
	path := "/notes/" + want.ID.String()
	got = expectJSON[api.Note](t, a.do(t, http.MethodGet, path, nil), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GET %s = %+v, want %+v", path, got, want)
	}

	// List: pages of exactly limit items, newest first, until next_cursor is absent.
	const total = 5
	for n := 2; n <= total; n++ {
		expectJSON[api.Note](t, a.do(t, http.MethodPost, "/notes", testNoteInput(n)), http.StatusCreated)
	}
	var ids []uuid.UUID
	var sizes []int
	for url := "/notes?limit=2"; url != ""; {
		page := expectJSON[api.NoteList](t, a.do(t, http.MethodGet, url, nil), http.StatusOK)
		sizes = append(sizes, len(page.Items))
		for _, x := range page.Items {
			ids = append(ids, x.ID)
		}
		url = ""
		if page.NextCursor != nil {
			url = "/notes?limit=2&cursor=" + *page.NextCursor
		}
	}
	if !slices.Equal(sizes, []int{2, 2, 1}) {
		t.Errorf("page sizes = %v, want [2 2 1]", sizes)
	}
	wantIDs := []uuid.UUID{servicetest.ID(5), servicetest.ID(4), servicetest.ID(3), servicetest.ID(2), servicetest.ID(1)}
	if !slices.Equal(ids, wantIDs) {
		t.Errorf("listed IDs = %v, want %v", ids, wantIDs)
	}

	// Update is a full replace: created_at is kept, updated_at advances.
	clock.Advance(time.Hour)
	in = testNoteInput(2)
	want = wantNote(want.ID, in, createdAt, clock.Now())
	got = expectJSON[api.Note](t, a.do(t, http.MethodPut, path, in), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PUT %s = %+v, want %+v", path, got, want)
	}
	got = expectJSON[api.Note](t, a.do(t, http.MethodGet, path, nil), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GET %s after PUT = %+v, want %+v", path, got, want)
	}

	// Delete, then the note is gone.
	expectNoContent(t, a.do(t, http.MethodDelete, path, nil))
	a.expectProblem(t, a.do(t, http.MethodGet, path, nil), http.StatusNotFound, "")
	a.expectProblem(t, a.do(t, http.MethodPut, path, in), http.StatusNotFound, "")
	a.expectProblem(t, a.do(t, http.MethodDelete, path, nil), http.StatusNotFound, "")
}

func TestNoteAPI_Invalid(t *testing.T) {
	valid := jsonObject(t, testNoteInput(1))
	path := "/notes/" + servicetest.ID(1).String()
	tests := []struct {
		name       string
		method     string
		path       string
		body       any
		wantStatus int
		wantField  string
	}{
		{"missing required field", http.MethodPost, "/notes", without(valid, "title"), http.StatusBadRequest, "/title"},
		{"too long string", http.MethodPost, "/notes", with(valid, "title", strings.Repeat("x", 256)), http.StatusBadRequest, "/title"},
		{"wrong type", http.MethodPost, "/notes", with(valid, "title", 1), http.StatusBadRequest, "/title"},
		{"unknown field", http.MethodPost, "/notes", with(valid, "id", servicetest.ID(1).String()), http.StatusBadRequest, "/id"},
		{"malformed JSON", http.MethodPost, "/notes", `{`, http.StatusBadRequest, ""},
		{"missing body", http.MethodPost, "/notes", nil, http.StatusBadRequest, ""},
		{"invalid update", http.MethodPut, path, without(valid, "title"), http.StatusBadRequest, "/title"},
		{"published_at after year 9999", http.MethodPost, "/notes", with(valid, "published_at", "9999-12-31T23:59:59-23:59"), http.StatusBadRequest, "/published_at"},
		{"published_at before year 1", http.MethodPut, path, with(valid, "published_at", "0001-01-01T00:00:00+00:01"), http.StatusBadRequest, "/published_at"},
		{"limit too small", http.MethodGet, "/notes?limit=0", nil, http.StatusBadRequest, "limit"},
		{"limit too large", http.MethodGet, "/notes?limit=101", nil, http.StatusBadRequest, "limit"},
		{"limit not a number", http.MethodGet, "/notes?limit=x", nil, http.StatusBadRequest, "limit"},
		{"malformed cursor", http.MethodGet, "/notes?cursor=not-a-cursor", nil, http.StatusBadRequest, "cursor"},
		{"malformed ID", http.MethodGet, "/notes/not-a-uuid", nil, http.StatusBadRequest, "id"},
		{"missing ID", http.MethodGet, path, nil, http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _ := newNoteTestAPI(t)
			a.expectProblem(t, a.do(t, tt.method, tt.path, tt.body), tt.wantStatus, tt.wantField)
		})
	}
}
