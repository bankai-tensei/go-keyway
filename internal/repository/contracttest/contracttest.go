// Package contracttest is the contract every repository implementation
// must pass. One suite, RunCRUD, runs against internal/repository/memory
// (plain `go test`), internal/repository/pg and internal/repository/dynamo
// (`go test -tags contract`, i.e. `make test-contract`), so the stores
// cannot drift apart.
//
// The contract, in brief (each rule is a named subtest of RunCRUD):
//
//   - Create stores a new item; an existing ID → domain.ErrConflict and the
//     stored item is unchanged.
//   - Get returns exactly what was stored (times compared as instants);
//     a missing ID → domain.ErrNotFound. Get is strongly consistent.
//   - Update replaces every field of an existing item (including CreatedAt:
//     preserving it is the service's job); a missing ID → domain.ErrNotFound
//     and nothing is created.
//   - Delete removes an item; a missing ID → domain.ErrNotFound.
//   - List returns full items in descending ID order (UUIDv7: newest first),
//     exactly min(Limit, remaining) per page. NextCursor is non-empty
//     exactly when more items follow (so a full last page has ""). Items is
//     never nil. A cursor is a keyset position: the next page holds the
//     items with ID < the cursor's ID, whether or not that item still exists.
//     Decode it with domain.ListParams.After; a bad cursor →
//     domain.ErrInvalidCursor.
//
// Callers (the service layer) guarantee 1 <= Limit <= domain.MaxLimit and
// that every time is domain.NormalizeTime'd; repositories may rely on both.
//
// The package has no build tag (internal/repository/memory runs it under
// plain `go test`); the pg and dynamo tests that call it carry the
// `contract` tag because they need compose.
package contracttest

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// CRUD is the repository shape under test. It matches the per-resource
// repository interfaces in internal/service structurally.
type CRUD[T any] interface {
	Create(ctx context.Context, item T) error
	Get(ctx context.Context, id uuid.UUID) (T, error)
	List(ctx context.Context, p domain.ListParams) (domain.Page[T], error)
	Update(ctx context.Context, item T) error
	Delete(ctx context.Context, id uuid.UUID) error
}

// Harness adapts one resource and one store to the suite. T must be a
// struct with exported fields only (a domain entity).
type Harness[T any] struct {
	// Repo is the implementation under test.
	Repo CRUD[T]
	// Reset empties the store. It runs before every subtest.
	Reset func(ctx context.Context) error
	// New returns a valid item with the given ID, deterministic in n, with
	// every field populated and every time domain.NormalizeTime'd.
	// Nullable (pointer) fields are non-nil for odd n and nil for even n.
	New func(id uuid.UUID, n int) T
	// Mutate returns a copy of item with every field except the ID changed
	// (including CreatedAt and UpdatedAt; nullable fields flip between nil
	// and non-nil). It must not modify item through its pointer fields.
	Mutate func(item T) T
	// ID returns the item's ID.
	ID func(item T) uuid.UUID
	// ListSettle is 0 for stores whose List is strongly consistent. When
	// > 0, List assertions are retried until they hold or ListSettle has
	// elapsed (DynamoDB lists read an eventually consistent GSI). Get is
	// never retried.
	ListSettle time.Duration
}

// RunCRUD runs the contract suite. It does not call t.Parallel.
func RunCRUD[T any](t *testing.T, h Harness[T]) {
	t.Helper()
	runCRUD[T](stdT{t}, h)
}

// tb is the part of *testing.T the suite uses. It exists so the suite's own
// tests can run it against deliberately wrong repositories and observe the
// failures without failing themselves.
type tb interface {
	Helper()
	Context() context.Context
	Fatalf(format string, args ...any)
	Run(name string, f func(t tb)) bool
}

type stdT struct{ *testing.T }

func (s stdT) Run(name string, f func(t tb)) bool {
	return s.T.Run(name, func(t *testing.T) { f(stdT{t}) })
}
