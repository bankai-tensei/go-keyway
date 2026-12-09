package pgretry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

var (
	errSerialization = fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "40001", Message: "could not serialize access"})
	errUnique        = &pgconn.PgError{Code: "23505"}
)

// DoLogged logs one line per piece of work that needed retries, and an
// ERROR when the attempts ran out; first-attempt successes log nothing.
func TestDoLogged(t *testing.T) {
	fast := Policy{MaxAttempts: 3, BaseDelay: time.Microsecond, MaxDelay: time.Microsecond}
	for _, tt := range []struct {
		name  string
		fails int   // 40001s before the outcome
		final error // outcome after the failures
		want  string
	}{
		{"first attempt", 0, nil, ""},
		{"resolved", 2, nil, `level=INFO msg="serialization conflict (SQLSTATE 40001) resolved by retrying" op=notes.update attempts=3`},
		{"exhausted", 3, nil, `level=ERROR msg="serialization conflict (SQLSTATE 40001): retries exhausted" op=notes.update attempts=3`},
		{"other error after retry", 1, errUnique, `level=WARN msg="retried after a serialization conflict (SQLSTATE 40001), then failed" op=notes.update attempts=2`},
		{"unexpected error after retry", 1, errors.New("pg: commit: connection reset"), `level=WARN msg="retried after a serialization conflict (SQLSTATE 40001), then failed" op=notes.update attempts=2`},
		// A business refusal after a retry is normal under contention: INFO.
		{"conflict reason after retry", 1, fmt.Errorf("lend book: %w", domain.NewConflict("no_copy_available", "Every copy is on loan.")), `level=INFO msg="retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason" op=notes.update attempts=2`},
		{"conflict after retry", 1, fmt.Errorf("pg: notes.create: %w", domain.ErrConflict), `level=INFO msg="retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason" op=notes.update attempts=2`},
		{"not found after retry", 2, fmt.Errorf("pg: notes.get: %w", domain.ErrNotFound), `level=INFO msg="retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason" op=notes.update attempts=3`},
		{"invalid argument after retry", 1, domain.InvalidArgument(domain.FieldError{Field: "/seats", Message: "too many"}), `level=INFO msg="retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason" op=notes.update attempts=2`},
		{"invalid cursor after retry", 1, domain.ErrInvalidCursor, `level=INFO msg="retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason" op=notes.update attempts=2`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: dropTime}))
			_ = DoLogged(t.Context(), fast, log, "notes.update", func(attempt int) error {
				if attempt <= tt.fails {
					return errSerialization
				}
				return tt.final
			})
			got := strings.TrimSpace(buf.String())
			if tt.want == "" {
				if got != "" {
					t.Fatalf("logged %q, want nothing", got)
				}
				return
			}
			if !strings.HasPrefix(got, tt.want) || strings.Contains(got, "\n") {
				t.Fatalf("logged\n%s\nwant one line starting with\n%s", got, tt.want)
			}
		})
	}
}

func dropTime(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

func TestIsSerializationFailure(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("x"), false},
		{errUnique, false},
		{errSerialization, true},
		{&pgconn.PgError{Code: "40P01"}, false},
	} {
		if got := IsSerializationFailure(tt.err); got != tt.want {
			t.Errorf("IsSerializationFailure(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

var fast = Policy{MaxAttempts: 4, BaseDelay: time.Microsecond, MaxDelay: 10 * time.Microsecond}

func TestDo(t *testing.T) {
	t.Run("retries 40001 until success", func(t *testing.T) {
		calls := 0
		err := Do(t.Context(), fast, func(attempt int) error {
			calls++
			if attempt != calls {
				t.Errorf("attempt = %d on call %d", attempt, calls)
			}
			if calls < 3 {
				return errSerialization
			}
			return nil
		})
		if err != nil || calls != 3 {
			t.Fatalf("err = %v, calls = %d; want nil, 3", err, calls)
		}
	})
	t.Run("does not retry other errors", func(t *testing.T) {
		calls := 0
		err := Do(t.Context(), fast, func(int) error { calls++; return errUnique })
		if !errors.Is(err, errUnique) || calls != 1 {
			t.Fatalf("err = %v, calls = %d; want errUnique, 1", err, calls)
		}
	})
	t.Run("gives up after MaxAttempts", func(t *testing.T) {
		calls := 0
		err := Do(t.Context(), fast, func(int) error { calls++; return errSerialization })
		if !IsSerializationFailure(err) || calls != fast.MaxAttempts {
			t.Fatalf("err = %v, calls = %d; want a 40001, %d", err, calls, fast.MaxAttempts)
		}
	})
	t.Run("stops when the context is done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		err := Do(ctx, Policy{MaxAttempts: 100, BaseDelay: time.Hour, MaxDelay: time.Hour}, func(int) error {
			calls++
			cancel()
			return errSerialization
		})
		if !errors.Is(err, context.Canceled) || !IsSerializationFailure(err) || calls != 1 {
			t.Fatalf("err = %v, calls = %d; want context.Canceled wrapping the 40001, 1", err, calls)
		}
	})
}

func TestBackoff(t *testing.T) {
	p := Policy{BaseDelay: 10 * time.Millisecond, MaxDelay: 80 * time.Millisecond}
	for attempt, ceiling := range map[int]time.Duration{1: 10, 2: 20, 3: 40, 4: 80, 5: 80, 50: 80} {
		for range 100 {
			if d := p.backoff(attempt); d < 0 || d >= ceiling*time.Millisecond {
				t.Fatalf("backoff(%d) = %s, want [0, %dms)", attempt, d, ceiling)
			}
		}
	}
}
