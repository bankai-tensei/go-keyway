package service_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// Helpers shared by the per-resource service tests (<resource>_test.go).

// countingTx is a TxRunner that counts Run calls.
type countingTx struct{ runs int }

func (c *countingTx) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	c.runs++
	return fn(ctx)
}

func ptr[V any](v V) *V { return &v }

func wantErr(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("error = %v, want %v", err, target)
	}
}

// wantFieldError fails unless err is a domain.InvalidArgument naming field.
func wantFieldError(t *testing.T, err error, field string) {
	t.Helper()
	ia, ok := errors.AsType[*domain.InvalidArgumentError](err)
	if !ok || !slices.ContainsFunc(ia.Fields, func(f domain.FieldError) bool { return f.Field == field }) {
		t.Fatalf("error = %v, want domain.InvalidArgument for %s", err, field)
	}
}

// outOfRangeTimes are valid RFC 3339 inputs whose UTC year is outside
// domain.MinTimeYear..MaxTimeYear (year 10000 and year 0).
var outOfRangeTimes = []time.Time{
	time.Date(9999, 12, 31, 23, 59, 59, 0, time.FixedZone("", -(23*3600+59*60))),
	time.Date(1, 1, 1, 0, 0, 0, 0, time.FixedZone("", 60)),
}

// TestSharedHelpers checks the helpers above on their own. The generated
// <resource>_test.go files use them; this test also keeps them in use in a
// tree without resources (after gen remove-samples), where the linter
// would otherwise report them as unused.
func TestSharedHelpers(t *testing.T) {
	tx := &countingTx{}
	if err := tx.Run(t.Context(), func(context.Context) error { return nil }); err != nil || tx.runs != 1 {
		t.Errorf("countingTx: err = %v, runs = %d", err, tx.runs)
	}
	if *ptr(3) != 3 {
		t.Error("ptr")
	}
	wantErr(t, fmt.Errorf("wrapped: %w", domain.ErrNotFound), domain.ErrNotFound)
	wantFieldError(t, domain.InvalidArgument(domain.FieldError{Field: "title", Message: "must not be empty"}), "title")
	for _, at := range outOfRangeTimes {
		if len(domain.CheckTime("at", at)) != 1 {
			t.Errorf("outOfRangeTimes: %v passes domain.CheckTime", at)
		}
	}
}

func TestNoTx(t *testing.T) {
	calls := 0
	want := errors.New("boom")
	err := service.NoTx{}.Run(t.Context(), func(context.Context) error {
		calls++
		return want
	})
	if calls != 1 || !errors.Is(err, want) {
		t.Fatalf("NoTx.Run: calls = %d, err = %v", calls, err)
	}
}

func TestDefaults(t *testing.T) {
	if now := service.Now(); now.Location() != time.UTC {
		t.Errorf("Now() location = %v, want UTC", now.Location())
	}
	a, errA := service.NewID()
	b, errB := service.NewID()
	if errA != nil || errB != nil || a.Version() != 7 || a == b {
		t.Errorf("NewID() = %s, %v / %s, %v; want two distinct UUIDv7", a, errA, b, errB)
	}
}
