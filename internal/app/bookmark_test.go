package app

import (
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

func newBookmarkTestAPI(t *testing.T) (*testAPI, *servicetest.Clock) {
	t.Helper()
	clock := servicetest.NewClock()
	repo := memory.New(func(x domain.Bookmark) uuid.UUID { return x.ID })
	svc := service.NewBookmarkService(repo, service.NoTx{}, clock.Now, servicetest.IDs())
	return newTestAPI(t, handler.Deps{BookmarkService: svc}), clock
}

// testBookmarkInput is the request body of servicetest.BookmarkInput(n), the one
// place where valid bookmark inputs are built (shared with the service test).
func testBookmarkInput(n int) api.BookmarkInput {
	in := servicetest.BookmarkInput(n)
	return api.BookmarkInput{
		URL:      in.URL,
		Title:    in.Title,
		Archived: in.Archived,
		ReadAt:   in.ReadAt,
	}
}

// wantBookmark is the response body the API must return for in.
func wantBookmark(id uuid.UUID, in api.BookmarkInput, createdAt, updatedAt time.Time) api.Bookmark {
	return api.Bookmark{
		ID:        id,
		URL:       in.URL,
		Title:     in.Title,
		Archived:  in.Archived,
		ReadAt:    domain.NormalizeTimePtr(in.ReadAt),
		CreatedAt: domain.NormalizeTime(createdAt),
		UpdatedAt: domain.NormalizeTime(updatedAt),
	}
}

func TestBookmarkAPI_CRUD(t *testing.T) {
	a, clock := newBookmarkTestAPI(t)
	createdAt := clock.Now()

	// Create, then get.
	in := testBookmarkInput(1)
	want := wantBookmark(servicetest.ID(1), in, createdAt, createdAt)
	got := expectJSON[api.Bookmark](t, a.do(t, http.MethodPost, "/bookmarks", in), http.StatusCreated)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("POST /bookmarks = %+v, want %+v", got, want)
	}
	path := "/bookmarks/" + want.ID.String()
	got = expectJSON[api.Bookmark](t, a.do(t, http.MethodGet, path, nil), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GET %s = %+v, want %+v", path, got, want)
	}

	// List: pages of exactly limit items, newest first, until next_cursor is absent.
	const total = 5
	for n := 2; n <= total; n++ {
		expectJSON[api.Bookmark](t, a.do(t, http.MethodPost, "/bookmarks", testBookmarkInput(n)), http.StatusCreated)
	}
	var ids []uuid.UUID
	var sizes []int
	for url := "/bookmarks?limit=2"; url != ""; {
		page := expectJSON[api.BookmarkList](t, a.do(t, http.MethodGet, url, nil), http.StatusOK)
		sizes = append(sizes, len(page.Items))
		for _, x := range page.Items {
			ids = append(ids, x.ID)
		}
		url = ""
		if page.NextCursor != nil {
			url = "/bookmarks?limit=2&cursor=" + *page.NextCursor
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
	in = testBookmarkInput(2)
	want = wantBookmark(want.ID, in, createdAt, clock.Now())
	got = expectJSON[api.Bookmark](t, a.do(t, http.MethodPut, path, in), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PUT %s = %+v, want %+v", path, got, want)
	}
	got = expectJSON[api.Bookmark](t, a.do(t, http.MethodGet, path, nil), http.StatusOK)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GET %s after PUT = %+v, want %+v", path, got, want)
	}

	// Delete, then the bookmark is gone.
	expectNoContent(t, a.do(t, http.MethodDelete, path, nil))
	a.expectProblem(t, a.do(t, http.MethodGet, path, nil), http.StatusNotFound, "")
	a.expectProblem(t, a.do(t, http.MethodPut, path, in), http.StatusNotFound, "")
	a.expectProblem(t, a.do(t, http.MethodDelete, path, nil), http.StatusNotFound, "")
}

func TestBookmarkAPI_Invalid(t *testing.T) {
	valid := jsonObject(t, testBookmarkInput(1))
	path := "/bookmarks/" + servicetest.ID(1).String()
	tests := []struct {
		name       string
		method     string
		path       string
		body       any
		wantStatus int
		wantField  string
	}{
		{"missing required field", http.MethodPost, "/bookmarks", without(valid, "url"), http.StatusBadRequest, "/url"},
		{"too long string", http.MethodPost, "/bookmarks", with(valid, "url", strings.Repeat("x", 256)), http.StatusBadRequest, "/url"},
		{"wrong type", http.MethodPost, "/bookmarks", with(valid, "url", 1), http.StatusBadRequest, "/url"},
		{"unknown field", http.MethodPost, "/bookmarks", with(valid, "id", servicetest.ID(1).String()), http.StatusBadRequest, "/id"},
		{"malformed JSON", http.MethodPost, "/bookmarks", `{`, http.StatusBadRequest, ""},
		{"missing body", http.MethodPost, "/bookmarks", nil, http.StatusBadRequest, ""},
		{"invalid update", http.MethodPut, path, without(valid, "url"), http.StatusBadRequest, "/url"},
		{"read_at after year 9999", http.MethodPost, "/bookmarks", with(valid, "read_at", "9999-12-31T23:59:59-23:59"), http.StatusBadRequest, "/read_at"},
		{"read_at before year 1", http.MethodPut, path, with(valid, "read_at", "0001-01-01T00:00:00+00:01"), http.StatusBadRequest, "/read_at"},
		{"limit too small", http.MethodGet, "/bookmarks?limit=0", nil, http.StatusBadRequest, "limit"},
		{"limit too large", http.MethodGet, "/bookmarks?limit=101", nil, http.StatusBadRequest, "limit"},
		{"limit not a number", http.MethodGet, "/bookmarks?limit=x", nil, http.StatusBadRequest, "limit"},
		{"malformed cursor", http.MethodGet, "/bookmarks?cursor=not-a-cursor", nil, http.StatusBadRequest, "cursor"},
		{"malformed ID", http.MethodGet, "/bookmarks/not-a-uuid", nil, http.StatusBadRequest, "id"},
		{"missing ID", http.MethodGet, path, nil, http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _ := newBookmarkTestAPI(t)
			a.expectProblem(t, a.do(t, tt.method, tt.path, tt.body), tt.wantStatus, tt.wantField)
		})
	}
}
