package contracttest

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// These tests prove the suite catches broken repositories: each bug below
// must make a specific subtest fail, and the bug-free repo must pass.

type bug int

const (
	noBug                bug = iota
	ascendingOrder           // List sorts by ID ascending
	insertionOrder           // List returns items in insertion order
	timestampOnlyOrder       // List sorts by the UUIDv7 timestamp only
	nextOnFullLastPage       // NextCursor set whenever the page is full
	shortPages               // pages hold Limit-1 items when Limit > 1
	keysOnlyList             // List returns only IDs (e.g. a KEYS_ONLY GSI)
	nilEmptyItems            // empty page has nil Items
	createOverwrites         // Create with an existing ID overwrites, no error
	getMissingNoError        // Get of a missing ID returns a zero item and nil
	updateUpserts            // Update of a missing ID creates it
	updateKeepsCreatedAt     // Update does not write CreatedAt
	deleteSilent             // Delete of a missing ID returns nil
	truncateToSeconds        // stored times lose sub-second precision
	dropsNullable            // nullable field is never stored
	ignoresBadCursor         // invalid cursor is treated as "first page"
	cursorNeedsItem          // cursor whose item was deleted fails
	offsetCursor             // cursor is an offset, not a keyset position
)

var bugTests = []struct {
	name string
	bug  bug
	want string // a subtest that must fail
}{
	{"ascendingOrder", ascendingOrder, "List/Order"},
	{"insertionOrder", insertionOrder, "List/Order"},
	{"timestampOnlyOrder", timestampOnlyOrder, "List/Order"},
	{"nextOnFullLastPage", nextOnFullLastPage, "List/Paging/n=6,limit=3"},
	{"shortPages", shortPages, "List/Paging/n=7,limit=3"},
	{"keysOnlyList", keysOnlyList, "List/Order"},
	{"nilEmptyItems", nilEmptyItems, "List/Empty"},
	{"createOverwrites", createOverwrites, "Create/DuplicateID"},
	{"getMissingNoError", getMissingNoError, "Get/Missing"},
	{"updateUpserts", updateUpserts, "Update/Missing"},
	{"updateKeepsCreatedAt", updateKeepsCreatedAt, "Update/FullReplace"},
	{"deleteSilent", deleteSilent, "Delete/Missing"},
	{"truncateToSeconds", truncateToSeconds, "Create/RoundTrip"},
	{"dropsNullable", dropsNullable, "Create/RoundTrip"},
	{"ignoresBadCursor", ignoresBadCursor, "Cursor/Invalid"},
	{"cursorNeedsItem", cursorNeedsItem, "Cursor/DeletedItem"},
	{"offsetCursor", offsetCursor, "Cursor/ConcurrentInserts"},
}

func TestSuitePassesCorrectRepo(t *testing.T) {
	if failed := runFake(newBuggy(noBug)); len(failed) > 0 {
		t.Fatalf("suite failed a correct repository:\n%s", strings.Join(failed, "\n"))
	}
}

func TestSuiteCatchesBugs(t *testing.T) {
	for _, tc := range bugTests {
		t.Run(tc.name, func(t *testing.T) {
			failed := runFake(newBuggy(tc.bug))
			for _, f := range failed {
				if strings.HasPrefix(f, tc.want+": ") {
					t.Logf("caught: %s", f)
					return
				}
			}
			t.Fatalf("subtest %s did not fail; failures:\n%s", tc.want, strings.Join(failed, "\n"))
		})
	}
}

func TestSuiteRejectsBadHarness(t *testing.T) {
	h := SpecimenHarness(newBuggy(noBug), func(context.Context) error { return nil })
	mutate := h.Mutate
	h.Mutate = func(x Specimen) Specimen { y := mutate(x); y.CreatedAt = x.CreatedAt; return y }
	failed := runFakeHarness(h)
	if len(failed) != 1 || !strings.Contains(failed[0], "left CreatedAt unchanged") {
		t.Fatalf("want one harness failure about CreatedAt, got:\n%s", strings.Join(failed, "\n"))
	}
}

// The harness messages about nullable fields say which rule is broken:
// New's (non-nil for odd n, nil for even n) or Mutate's (flip nil and
// non-nil), for even n too.
func TestSuiteRejectsBadNullableHarness(t *testing.T) {
	t.Run("Mutate keeps the field", func(t *testing.T) {
		h := SpecimenHarness(newBuggy(noBug), func(context.Context) error { return nil })
		mutate := h.Mutate
		h.Mutate = func(x Specimen) Specimen { y := mutate(x); y.SeenAt = x.SeenAt; return y }
		got := strings.Join(runFakeHarness(h), "\n")
		for _, want := range []string{
			"Mutate(New(id, 1)).SeenAt is &", "want nil: Mutate must flip every nullable field between nil and non-nil, and New(id, 1).SeenAt is non-nil",
			"Mutate(New(id, 2)).SeenAt is nil, want non-nil: Mutate must flip every nullable field between nil and non-nil, and New(id, 2).SeenAt is nil",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("harness failure does not contain %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "odd n") {
			t.Errorf("a Mutate mistake is reported with New's rule:\n%s", got)
		}
	})
	t.Run("New sets the field for even n", func(t *testing.T) {
		h := SpecimenHarness(newBuggy(noBug), func(context.Context) error { return nil })
		h.New = func(id uuid.UUID, n int) Specimen {
			at := fixtureTime(n)
			return Specimen{ID: id, Label: fmt.Sprint(n), Count: int64(n), SeenAt: ptr(at), CreatedAt: at, UpdatedAt: at}
		}
		got := strings.Join(runFakeHarness(h), "\n")
		if want := "New(id, 2).SeenAt is &"; !strings.Contains(got, want) ||
			!strings.Contains(got, "want nil: New must make every nullable field non-nil for odd n and nil for even n") {
			t.Errorf("harness failure does not name New's rule for New(id, 2):\n%s", got)
		}
	})
}

func TestSuiteListSettle(t *testing.T) {
	r := newBuggy(noBug)
	r.lag = 1
	h := SpecimenHarness(r, func(context.Context) error { r.reset(); return nil })
	if failed := runFakeHarness(h); len(failed) == 0 {
		t.Fatal("ListSettle = 0: a lagging List passed; List assertions must not be retried")
	}
	h.ListSettle = 2 * time.Second
	if failed := runFakeHarness(h); len(failed) > 0 {
		t.Fatalf("ListSettle = 2s: a List that catches up failed:\n%s", strings.Join(failed, "\n"))
	}
	r.bug = ascendingOrder
	h.ListSettle = 100 * time.Millisecond
	if failed := runFakeHarness(h); !slices.ContainsFunc(failed, func(f string) bool {
		return strings.HasPrefix(f, "List/Order: ") && strings.Contains(f, "still failing after ListSettle")
	}) {
		t.Fatalf("ListSettle > 0 must still fail a List that never becomes right; failures:\n%s", strings.Join(failed, "\n"))
	}
}

// ---------------------------------------------------------------- fake t

type failNow struct{}

// fakeT records "path: message" for every Fatalf instead of failing.
type fakeT struct {
	path     string
	failures *[]string
}

func (f *fakeT) Helper()                  {}
func (f *fakeT) Context() context.Context { return context.Background() }

func (f *fakeT) Fatalf(format string, args ...any) {
	*f.failures = append(*f.failures, f.path+": "+fmt.Sprintf(format, args...))
	panic(failNow{})
}

func (f *fakeT) Run(name string, fn func(tb)) bool {
	path := name
	if f.path != "" {
		path = f.path + "/" + name
	}
	before := len(*f.failures)
	catch(func() { fn(&fakeT{path: path, failures: f.failures}) })
	return len(*f.failures) == before
}

func catch(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(failNow); !ok {
				panic(r)
			}
		}
	}()
	fn()
}

func runFake(r *buggyRepo) []string {
	return runFakeHarness(SpecimenHarness(r, func(context.Context) error { r.reset(); return nil }))
}

func runFakeHarness(h Harness[Specimen]) []string {
	var failures []string
	catch(func() { runCRUD(&fakeT{failures: &failures}, h) })
	return failures
}

// ------------------------------------------------------------ buggy repo

type buggyRepo struct {
	bug   bug
	items map[uuid.UUID]Specimen
	order []uuid.UUID // insertion order
	// lag > 0: after every write, the next lag List calls return an
	// empty page, like a GSI that has not caught up yet.
	lag, staleLists int
}

func newBuggy(b bug) *buggyRepo {
	r := &buggyRepo{bug: b}
	r.reset()
	return r
}

func (r *buggyRepo) reset() { r.items, r.order = map[uuid.UUID]Specimen{}, nil }

func (r *buggyRepo) store(x Specimen) {
	if r.bug == truncateToSeconds {
		x.CreatedAt = x.CreatedAt.Truncate(time.Second)
		x.UpdatedAt = x.UpdatedAt.Truncate(time.Second)
	}
	if r.bug == dropsNullable {
		x.SeenAt = nil
	}
	if _, ok := r.items[x.ID]; !ok {
		r.order = append(r.order, x.ID)
	}
	r.items[x.ID] = x
	r.staleLists = r.lag
}

func (r *buggyRepo) Create(_ context.Context, x Specimen) error {
	if _, ok := r.items[x.ID]; ok && r.bug != createOverwrites {
		return domain.ErrConflict
	}
	r.store(x)
	return nil
}

func (r *buggyRepo) Get(_ context.Context, id uuid.UUID) (Specimen, error) {
	x, ok := r.items[id]
	if !ok && r.bug != getMissingNoError {
		return Specimen{}, domain.ErrNotFound
	}
	return x, nil
}

func (r *buggyRepo) Update(_ context.Context, x Specimen) error {
	old, ok := r.items[x.ID]
	if !ok && r.bug != updateUpserts {
		return domain.ErrNotFound
	}
	if r.bug == updateKeepsCreatedAt {
		x.CreatedAt = old.CreatedAt
	}
	r.store(x)
	return nil
}

func (r *buggyRepo) Delete(_ context.Context, id uuid.UUID) error {
	if _, ok := r.items[id]; !ok {
		if r.bug == deleteSilent {
			return nil
		}
		return domain.ErrNotFound
	}
	delete(r.items, id)
	r.staleLists = r.lag
	r.order = slices.DeleteFunc(r.order, func(x uuid.UUID) bool { return x == id })
	return nil
}

func (r *buggyRepo) List(_ context.Context, p domain.ListParams) (domain.Page[Specimen], error) {
	ids := slices.Clone(r.order)
	switch r.bug {
	case insertionOrder:
	case timestampOnlyOrder:
		slices.SortStableFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(b[:6], a[:6]) })
	case ascendingOrder:
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	default:
		slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(b[:], a[:]) })
	}

	start := 0
	after, ok, err := p.After()
	switch {
	case err != nil && r.bug == ignoresBadCursor:
	case err != nil:
		return domain.Page[Specimen]{}, err
	case ok && r.bug == offsetCursor:
		start = int(binary.BigEndian.Uint64(after[8:]))
	case ok && r.bug == cursorNeedsItem:
		i := slices.Index(ids, after)
		if i < 0 {
			return domain.Page[Specimen]{}, domain.ErrNotFound
		}
		start = i + 1
	case r.staleLists > 0: // models an eventually consistent index
		r.staleLists--
		return domain.Page[Specimen]{Items: []Specimen{}}, nil
	case ok:
		for start < len(ids) && bytes.Compare(ids[start][:], after[:]) >= 0 {
			start++
		}
	}

	size := p.Limit
	if r.bug == shortPages && size > 1 {
		size--
	}
	end := min(start+size, len(ids))
	items := []Specimen{}
	if r.bug == nilEmptyItems {
		items = nil
	}
	for _, id := range ids[start:end] {
		x := r.items[id]
		if r.bug == keysOnlyList {
			x = Specimen{ID: id}
		}
		items = append(items, x)
	}
	page := domain.Page[Specimen]{Items: items}
	more := end < len(ids)
	if r.bug == nextOnFullLastPage {
		more = len(items) == p.Limit
	}
	if more {
		var c uuid.UUID
		if r.bug == offsetCursor {
			binary.BigEndian.PutUint64(c[8:], uint64(end))
		} else {
			c = ids[end-1]
		}
		page.NextCursor = domain.EncodeCursor(c)
	}
	return page, nil
}
