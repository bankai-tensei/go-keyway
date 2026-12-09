package memory_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/repository/contracttest"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
)

// The contract runs on contracttest.Specimen, an entity of no resource:
// memory.Repo is generic, so one entity type covers it, and the test does
// not depend on which resources the tree has.
func TestContract(t *testing.T) {
	repo := memory.New(func(x contracttest.Specimen) uuid.UUID { return x.ID })
	contracttest.RunCRUD(t, contracttest.SpecimenHarness(repo, reset(repo)))
}

func reset[T any](r *memory.Repo[T]) func(context.Context) error {
	return func(context.Context) error { r.Reset(); return nil }
}

func TestNoAliasing(t *testing.T) {
	ctx := t.Context()
	repo := memory.New(func(x contracttest.Specimen) uuid.UUID { return x.ID })
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pub := at
	x := contracttest.Specimen{ID: uuid.Must(uuid.NewV7()), SeenAt: &pub, CreatedAt: at, UpdatedAt: at}
	if err := repo.Create(ctx, x); err != nil {
		t.Fatal(err)
	}
	pub = pub.Add(time.Hour) // caller mutates its pointer after Create
	got, err := repo.Get(ctx, x.ID)
	if err != nil || !got.SeenAt.Equal(at) {
		t.Fatalf("stored item changed through the caller's pointer: %v, %v", got.SeenAt, err)
	}
	*got.SeenAt = at.Add(2 * time.Hour) // caller mutates what Get returned
	if again, _ := repo.Get(ctx, x.ID); !again.SeenAt.Equal(at) {
		t.Fatalf("stored item changed through Get's pointer: %v", again.SeenAt)
	}
}

func TestRejectsServiceBugs(t *testing.T) {
	ctx := t.Context()
	repo := memory.New(func(x contracttest.Specimen) uuid.UUID { return x.ID })
	for _, limit := range []int{0, -1, domain.MaxLimit + 1} {
		if _, err := repo.List(ctx, domain.ListParams{Limit: limit}); err == nil {
			t.Errorf("List(Limit %d) = nil error, want an error (the service must clamp Limit)", limit)
		}
	}
	now := time.Now() // local zone, nanoseconds
	if err := repo.Create(ctx, contracttest.Specimen{ID: uuid.Must(uuid.NewV7()), CreatedAt: now, UpdatedAt: now}); err == nil {
		t.Error("Create with non-normalized times = nil error, want an error")
	}
}

func TestAll(t *testing.T) {
	ctx := t.Context()
	repo := memory.New(func(x contracttest.Specimen) uuid.UUID { return x.ID })
	if got := repo.All(); len(got) != 0 {
		t.Fatalf("All() on an empty Repo = %v, want none", got)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []uuid.UUID
	for range 3 {
		pub := at
		x := contracttest.Specimen{ID: uuid.Must(uuid.NewV7()), SeenAt: &pub, CreatedAt: at, UpdatedAt: at}
		if err := repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.ID)
	}
	got := repo.All()
	if len(got) != 3 || got[0].ID != ids[2] || got[1].ID != ids[1] || got[2].ID != ids[0] {
		t.Fatalf("All() = %v, want IDs %v in descending order", got, ids)
	}
	*got[0].SeenAt = at.Add(time.Hour) // caller mutates what All returned
	if again, _ := repo.Get(ctx, ids[2]); !again.SeenAt.Equal(at) {
		t.Fatalf("stored item changed through All's pointer: %v", again.SeenAt)
	}
}

// TestListWhere: a filtered list pages exactly like List over the kept
// items (the contract's paging rules), so test doubles of filtered list
// queries can rely on it.
func TestListWhere(t *testing.T) {
	ctx := t.Context()
	repo := memory.New(func(x contracttest.Specimen) uuid.UUID { return x.ID })
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []uuid.UUID // ids[i] has Count i; IDs ascend with i
	for i := range 10 {
		x := contracttest.Specimen{ID: uuid.Must(uuid.NewV7()), Count: int64(i), CreatedAt: at, UpdatedAt: at}
		if err := repo.Create(ctx, x); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, x.ID)
	}
	even := func(x contracttest.Specimen) bool { return x.Count%2 == 0 }
	counts := func(p domain.Page[contracttest.Specimen]) string {
		out := []int64{}
		for _, x := range p.Items {
			out = append(out, x.Count)
		}
		return fmt.Sprint(out)
	}
	pages := func(limit int, keep func(contracttest.Specimen) bool) string {
		var out []string
		p := domain.ListParams{Limit: limit}
		for range 20 {
			page, err := repo.ListWhere(ctx, p, keep)
			if err != nil {
				t.Fatal(err)
			}
			if page.Items == nil {
				t.Fatal("Items is nil, want an empty slice")
			}
			out = append(out, counts(page))
			if page.NextCursor == "" {
				return strings.Join(out, " ")
			}
			p.Cursor = page.NextCursor
		}
		t.Fatal("the pages do not end")
		return ""
	}
	for _, c := range []struct {
		name  string
		limit int
		keep  func(contracttest.Specimen) bool
		want  string
	}{
		{"limit 2", 2, even, "[8 6] [4 2] [0]"},
		// A full last page has no NextCursor (Limit+1 fetched, as List).
		{"limit 5", 5, even, "[8 6 4 2 0]"},
		{"nothing kept", 3, func(contracttest.Specimen) bool { return false }, "[]"},
		{"nil keeps everything", 4, nil, "[9 8 7 6] [5 4 3 2] [1 0]"},
	} {
		if got := pages(c.limit, c.keep); got != c.want {
			t.Errorf("%s: pages %s, want %s", c.name, got, c.want)
		}
	}

	// The cursor is a position: the next page continues below it even if
	// its item was deleted.
	first, err := repo.ListWhere(ctx, domain.ListParams{Limit: 2}, even)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, ids[6]); err != nil { // the cursor's item
		t.Fatal(err)
	}
	next, err := repo.ListWhere(ctx, domain.ListParams{Limit: 2, Cursor: first.NextCursor}, even)
	if err != nil {
		t.Fatal(err)
	}
	if got := counts(next); got != "[4 2]" {
		t.Errorf("after deleting the cursor's item: %s, want [4 2]", got)
	}

	for _, limit := range []int{0, domain.MaxLimit + 1} {
		if _, err := repo.ListWhere(ctx, domain.ListParams{Limit: limit}, even); err == nil {
			t.Errorf("ListWhere(Limit %d) = nil error, want an error (the service must clamp Limit)", limit)
		}
	}
	if _, err := repo.ListWhere(ctx, domain.ListParams{Limit: 1, Cursor: "!"}, even); !errors.Is(err, domain.ErrInvalidCursor) {
		t.Errorf("ListWhere(bad cursor) = %v, want domain.ErrInvalidCursor", err)
	}
}
