package repocheck

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, root, rel, src string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

const bookingRepo = `package pg

type BookingRepository struct{ db *DB }

func (r *BookingRepository) Create() error { return nil }
func (r *BookingRepository) Get() error    { return nil }
func (r *BookingRepository) List() error   { return nil }
func (r *BookingRepository) Update() error { return nil }
func (r *BookingRepository) Delete() error { return nil }
`

const overlapRepo = `package pg

type BookingOverlapRepository struct{ db *DB }

func (r *BookingOverlapRepository) CountOverlapping() (int64, error) { return 0, nil }
func (r BookingOverlapRepository) ArchiveEndedBefore() error         { return nil }
func (r *BookingOverlapRepository) helper()                         {}

type cache struct{}

func (cache) Get() {}
`

func TestUntested(t *testing.T) {
	root := t.TempDir()
	write(t, root, "internal/repository/pg/booking.go", bookingRepo)
	write(t, root, "internal/repository/pg/booking_overlap.go", overlapRepo)
	write(t, root, "internal/repository/pg/booking_contract_test.go", `//go:build contract

package pg

import ct "github.com/x/y/internal/repository/contracttest"

func TestBookingContract(t *testing.T) {
	ct.RunCRUD(t, ct.BookingHarness(NewBookingRepository(testDB), nil))
}
`)
	write(t, root, "internal/repository/pg/booking_overlap_contract_test.go", `//go:build contract

package pg

func TestCount(t *testing.T) {
	n, err := NewBookingOverlapRepository(testDB).CountOverlapping()
	_, _ = n, err
}
`)
	// A plain unit test does not count: it does not run on the real store.
	write(t, root, "internal/repository/pg/booking_overlap_test.go", `package pg

func TestArchive(t *testing.T) { _ = BookingOverlapRepository{}.ArchiveEndedBefore() }
`)
	got, err := Untested(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"internal/repository/pg/booking_overlap.go:6: BookingOverlapRepository.ArchiveEndedBefore is not called by any _contract_test.go in internal/repository/pg: every repository method needs a contract test on the real store (add it to internal/repository/pg/booking_overlap_contract_test.go; docs/agents/postgres.md 「クエリを足す」, docs/agents/extending.md 「リソースの手書きの拡張」)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Untested =\n%q\nwant\n%q", got, want)
	}
}

// TestUntestedCRUDWithoutHarness: the CRUD methods are covered only through
// contracttest.<R>Harness (or direct calls).
func TestUntestedCRUDWithoutHarness(t *testing.T) {
	root := t.TempDir()
	write(t, root, "internal/repository/dynamo/booking.go", bookingRepo)
	write(t, root, "internal/repository/dynamo/booking_contract_test.go", `//go:build contract

package dynamo

func TestBooking(t *testing.T) { _ = NewBookingRepository(nil).Get() }
`)
	got, err := Untested(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Errorf("Untested = %q, want Create, List, Update, Delete", got)
	}
}
