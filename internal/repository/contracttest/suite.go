package contracttest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

type suite[T any] struct{ h Harness[T] }

func runCRUD[T any](t tb, h Harness[T]) {
	t.Helper()
	if err := checkHarness(h); err != nil {
		t.Fatalf("contracttest: the Harness is wrong (fix the test, not the repository):\n%v", err)
	}
	s := &suite[T]{h: h}
	groups := []struct {
		name  string
		tests []subtest
	}{
		{"Create", []subtest{
			{"RoundTrip", s.createRoundTrip},
			{"DuplicateID", s.createDuplicateID},
		}},
		{"Get", []subtest{
			{"Missing", s.getMissing},
		}},
		{"Update", []subtest{
			{"FullReplace", s.updateFullReplace},
			{"Missing", s.updateMissing},
		}},
		{"Delete", []subtest{
			{"Removes", s.deleteRemoves},
			{"Missing", s.deleteMissing},
		}},
		{"List", []subtest{
			{"Empty", s.listEmpty},
			{"Order", s.listOrder},
			{"Paging", s.listPaging},
		}},
		{"Cursor", []subtest{
			{"Invalid", s.cursorInvalid},
			{"DeletedItem", s.cursorDeletedItem},
			{"ConcurrentInserts", s.cursorConcurrentInserts},
		}},
	}
	for _, g := range groups {
		t.Run(g.name, func(t tb) {
			for _, st := range g.tests {
				t.Run(st.name, st.f)
			}
		})
	}
}

type subtest struct {
	name string
	f    func(tb)
}

// ---------------------------------------------------------------- IDs

// testID returns a deterministic UUIDv7; testID(i) < testID(j) iff i < j.
// The suite uses multiples of 10 (and 25 in between); testID(20) and
// testID(30), testID(40) and testID(50), ... share a millisecond, so
// ordering must use all 16 ID bytes, not just the timestamp.
func testID(i int) uuid.UUID {
	var u uuid.UUID
	ms := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() + int64(i/20)
	binary.BigEndian.PutUint64(u[:8], uint64(ms)<<16)
	u[6] = 0x70         // version 7
	u[7] = byte(i % 20) // rand_a
	u[8] = 0x80         // RFC 9562 variant
	for j := 9; j < 16; j++ {
		u[j] = byte(i*31 + j)
	}
	return u
}

// ------------------------------------------------------------- helpers

func (s *suite[T]) reset(t tb) {
	t.Helper()
	if err := s.h.Reset(t.Context()); err != nil {
		t.Fatalf("Harness.Reset: %v", err)
	}
}

func (s *suite[T]) create(t tb, items ...T) {
	t.Helper()
	for _, it := range items {
		if err := s.h.Repo.Create(t.Context(), it); err != nil {
			t.Fatalf("Create(%s) = %v, want nil", s.h.ID(it), err)
		}
	}
}

// expectStored fails unless Get(ID(want)) returns want.
func (s *suite[T]) expectStored(t tb, rule string, want T) {
	t.Helper()
	got, err := s.h.Repo.Get(t.Context(), s.h.ID(want))
	if err != nil {
		t.Fatalf("%s\nGet(%s) = %v, want nil", rule, s.h.ID(want), err)
	}
	if d := diff(want, got); d != nil {
		t.Fatalf("%s\nGet(%s) differs from what was stored:%s", rule, s.h.ID(want), showDiff(d))
	}
}

func (s *suite[T]) expectMissing(t tb, rule string, id uuid.UUID) {
	t.Helper()
	if _, err := s.h.Repo.Get(t.Context(), id); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("%s\nGet(%s) = %v, want domain.ErrNotFound", rule, id, err)
	}
}

// seed stores n items with IDs testID(10), testID(20), ... in a scrambled
// order (so neither insertion order nor New's n follows ID order) and
// returns them in list order: ID descending.
func (s *suite[T]) seed(t tb, n int) []T {
	t.Helper()
	items := make([]T, n)
	for pos, i := range rand.New(rand.NewPCG(1, uint64(n))).Perm(n) {
		items[i] = s.h.New(testID(10*i+10), pos+1)
		s.create(t, items[i])
	}
	slices.Reverse(items)
	return items
}

// eventually runs a List check, retrying for up to Harness.ListSettle.
func (s *suite[T]) eventually(t tb, rule string, check func() error) {
	t.Helper()
	deadline := time.Now().Add(s.h.ListSettle)
	for {
		err := check()
		if err == nil {
			return
		}
		if s.h.ListSettle <= 0 {
			t.Fatalf("%s\n%v", rule, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s\n%v\n(still failing after ListSettle = %v)", rule, err, s.h.ListSettle)
		}
		time.Sleep(min(100*time.Millisecond, s.h.ListSettle/5))
	}
}

// walk lists from cursor with the given limit until NextCursor is empty and
// checks that the pages hold exactly want, in order, with correct paging.
func (s *suite[T]) walk(t tb, cursor string, limit int, want []T) error {
	remaining := want
	for page := 1; ; page++ {
		p := domain.ListParams{Cursor: cursor, Limit: limit}
		got, err := s.h.Repo.List(t.Context(), p)
		if err != nil {
			return fmt.Errorf("page %d: List(%+v) = %w, want nil", page, p, err)
		}
		if got.Items == nil {
			return fmt.Errorf("page %d: Items is nil; it must be a non-nil (possibly empty) slice", page)
		}
		wantN := min(limit, len(remaining))
		if len(got.Items) != wantN {
			return fmt.Errorf("page %d (Limit %d): got %d items %v, want %d %v; every page holds exactly min(Limit, remaining) items",
				page, limit, len(got.Items), s.ids(got.Items), wantN, s.ids(remaining[:wantN]))
		}
		for i, it := range got.Items {
			if s.h.ID(it) != s.h.ID(remaining[i]) {
				return fmt.Errorf("page %d (Limit %d): got IDs %v, want %v; List returns every item exactly once in descending ID order (newest UUIDv7 first)",
					page, limit, s.ids(got.Items), s.ids(remaining[:wantN]))
			}
			if d := diff(remaining[i], it); d != nil {
				return fmt.Errorf("page %d: item %s differs from what was stored (List must return full items, as Get does):%s", page, s.h.ID(it), showDiff(d))
			}
		}
		remaining = remaining[wantN:]
		switch {
		case len(remaining) > 0 && got.NextCursor == "":
			return fmt.Errorf("page %d (Limit %d): NextCursor is empty but %d more items remain", page, limit, len(remaining))
		case len(remaining) == 0 && got.NextCursor != "":
			return fmt.Errorf("page %d (Limit %d): NextCursor = %q but no items remain; NextCursor must be empty on the last page even when it is full (fetch Limit+1 items; see domain.NewPage)",
				page, limit, got.NextCursor)
		case len(remaining) == 0:
			return nil
		}
		cursor = got.NextCursor
	}
}

func (s *suite[T]) ids(items []T) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = s.h.ID(it).String()
	}
	return out
}

// --------------------------------------------------------------- tests

func (s *suite[T]) createRoundTrip(t tb) {
	s.reset(t)
	for _, n := range []int{1, 2} {
		x := s.h.New(testID(10*n), n)
		s.create(t, x)
		s.expectStored(t, fmt.Sprintf("Get must return exactly what Create stored (n=%d: nullable fields %s; times compare as instants at microsecond precision).", n, nullable(n)), x)
	}
}

func (s *suite[T]) createDuplicateID(t tb) {
	s.reset(t)
	x := s.h.New(testID(10), 1)
	s.create(t, x)
	if err := s.h.Repo.Create(t.Context(), s.h.Mutate(x)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("Create with an existing ID = %v, want domain.ErrConflict", err)
	}
	s.expectStored(t, "Create with an existing ID must leave the stored item unchanged.", x)
}

func (s *suite[T]) getMissing(t tb) {
	s.reset(t)
	s.create(t, s.h.New(testID(20), 1))
	s.expectMissing(t, "Get of an ID that was never created must return domain.ErrNotFound.", testID(10))
}

func (s *suite[T]) updateFullReplace(t tb) {
	s.reset(t)
	other := s.h.New(testID(90), 3)
	s.create(t, other)
	for _, n := range []int{1, 2} {
		x := s.h.New(testID(10*n), n)
		s.create(t, x)
		m := s.h.Mutate(x)
		if err := s.h.Repo.Update(t.Context(), m); err != nil {
			t.Fatalf("Update(%s) of an existing item = %v, want nil", s.h.ID(m), err)
		}
		s.expectStored(t, fmt.Sprintf("Update is a full replace: after Update(Mutate(x)), Get must return the mutated item in every field, including CreatedAt (n=%d: nullable fields go from %s to %s).", n, nullable(n), nullable(n+1)), m)
	}
	s.expectStored(t, "Update must not change other items.", other)
}

func (s *suite[T]) updateMissing(t tb) {
	s.reset(t)
	other := s.h.New(testID(90), 1)
	s.create(t, other)
	x := s.h.New(testID(10), 1)
	if err := s.h.Repo.Update(t.Context(), x); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Update of a missing ID = %v, want domain.ErrNotFound", err)
	}
	s.expectMissing(t, "Update of a missing ID must not create the item (no upsert).", testID(10))
	s.expectStored(t, "Update of a missing ID must not change other items.", other)
}

func (s *suite[T]) deleteRemoves(t tb) {
	s.reset(t)
	x, other := s.h.New(testID(10), 1), s.h.New(testID(90), 2)
	s.create(t, x, other)
	if err := s.h.Repo.Delete(t.Context(), testID(10)); err != nil {
		t.Fatalf("Delete of an existing item = %v, want nil", err)
	}
	s.expectMissing(t, "After Delete, Get must return domain.ErrNotFound.", testID(10))
	s.expectStored(t, "Delete must not change other items.", other)
}

func (s *suite[T]) deleteMissing(t tb) {
	s.reset(t)
	other := s.h.New(testID(90), 1)
	s.create(t, other)
	if err := s.h.Repo.Delete(t.Context(), testID(10)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Delete of a missing ID = %v, want domain.ErrNotFound", err)
	}
	s.expectStored(t, "Delete of a missing ID must not change other items.", other)
}

func (s *suite[T]) listEmpty(t tb) {
	s.reset(t)
	s.eventually(t, "List of an empty store must return non-nil empty Items and an empty NextCursor.", func() error {
		return s.walk(t, "", 10, nil)
	})
}

func (s *suite[T]) listOrder(t tb) {
	s.reset(t)
	items := s.seed(t, 9)
	s.eventually(t, "List must return full items in descending ID order.", func() error {
		return s.walk(t, "", domain.MaxLimit, items)
	})
}

func (s *suite[T]) listPaging(t tb) {
	for _, c := range []struct{ n, limit int }{{1, 1}, {3, 10}, {5, 1}, {7, 3}, {6, 3}} {
		t.Run(fmt.Sprintf("n=%d,limit=%d", c.n, c.limit), func(t tb) {
			s.reset(t)
			items := s.seed(t, c.n)
			s.eventually(t, fmt.Sprintf("Walking %d items with Limit %d must visit every item exactly once in order, with NextCursor set exactly when more items remain.", c.n, c.limit), func() error {
				return s.walk(t, "", c.limit, items)
			})
		})
	}
}

func (s *suite[T]) cursorInvalid(t tb) {
	s.reset(t)
	s.create(t, s.h.New(testID(10), 1))
	for _, c := range []string{"!", "not-a-cursor", "AAAA", domain.EncodeCursor(testID(10)) + "A", testID(10).String()} {
		p := domain.ListParams{Cursor: c, Limit: 10}
		if _, err := s.h.Repo.List(t.Context(), p); !errors.Is(err, domain.ErrInvalidCursor) {
			t.Fatalf("List(%+v) = %v, want domain.ErrInvalidCursor (decode the cursor with domain.ListParams.After)", p, err)
		}
	}
}

// firstPage lists the first page with the given limit, checks it is
// items[:limit] with a NextCursor, and returns the cursor.
func (s *suite[T]) firstPage(t tb, items []T, limit int) string {
	t.Helper()
	var cursor string
	s.eventually(t, "The first page must hold the newest items and a NextCursor.", func() error {
		p, err := s.h.Repo.List(t.Context(), domain.ListParams{Limit: limit})
		if err != nil {
			return fmt.Errorf("List(Limit %d) = %w", limit, err)
		}
		if !slices.Equal(s.ids(p.Items), s.ids(items[:limit])) || p.NextCursor == "" {
			return fmt.Errorf("first page: got IDs %v, NextCursor %q; want %v and a non-empty NextCursor", s.ids(p.Items), p.NextCursor, s.ids(items[:limit]))
		}
		cursor = p.NextCursor
		return nil
	})
	return cursor
}

func (s *suite[T]) cursorDeletedItem(t tb) {
	s.reset(t)
	items := s.seed(t, 5)
	cursor := s.firstPage(t, items, 2)
	if err := s.h.Repo.Delete(t.Context(), s.h.ID(items[1])); err != nil {
		t.Fatalf("Delete(%s) = %v", s.h.ID(items[1]), err)
	}
	s.eventually(t, "A cursor whose item has since been deleted must still continue from that position (the cursor is a keyset position: next page = IDs below it).", func() error {
		return s.walk(t, cursor, 2, items[2:])
	})
}

func (s *suite[T]) cursorConcurrentInserts(t tb) {
	s.reset(t)
	items := s.seed(t, 5) // IDs 50, 40, 30, 20, 10 (as testID(n))
	cursor := s.firstPage(t, items, 2)
	newer1, newer2 := s.h.New(testID(1000), 6), s.h.New(testID(1010), 7)
	older := s.h.New(testID(25), 8) // between items[2] (30) and items[3] (20)
	s.create(t, newer1, newer2, older)
	want := []T{items[2], older, items[3], items[4]}
	s.eventually(t, "After a cursor is issued, items created with higher IDs must not shift later pages (no item repeats; the cursor is a keyset position, not an offset), and an item created below the cursor must appear.", func() error {
		return s.walk(t, cursor, 2, want)
	})
}

func nullable(n int) string {
	if n%2 == 1 {
		return "set"
	}
	return "nil"
}
