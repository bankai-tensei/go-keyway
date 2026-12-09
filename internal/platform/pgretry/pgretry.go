// Package pgretry retries Postgres work that failed with SQLSTATE 40001
// (serialization_failure). Aurora DSQL uses optimistic concurrency control
// and reports every conflict, and statements that race a schema change, as
// 40001; local Postgres reports the same code for REPEATABLE READ
// conflicts. It is the one retry loop shared by internal/repository/pg
// (transactions and single statements) and internal/platform/pgmigrate.
//
// Only 40001 is retried. Work passed to Do must be safe to run more than
// once (idempotent, or a whole transaction that was rolled back).
package pgretry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// SerializationFailure is SQLSTATE 40001.
const SerializationFailure = "40001"

// IsSerializationFailure reports whether err (or an error it wraps) is a
// Postgres error with SQLSTATE 40001.
func IsSerializationFailure(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == SerializationFailure
}

// Policy bounds the retries.
type Policy struct {
	// MaxAttempts is the total number of attempts, including the first.
	MaxAttempts int
	// BaseDelay is the backoff ceiling before the second attempt; it doubles
	// for every further attempt up to MaxDelay. The actual sleep is drawn
	// uniformly from [0, ceiling) ("full jitter"), so racing callers spread
	// out instead of colliding again.
	BaseDelay time.Duration
	MaxDelay  time.Duration
}

// Default is the policy used unless a caller passes another one.
var Default = Policy{MaxAttempts: 10, BaseDelay: 5 * time.Millisecond, MaxDelay: 500 * time.Millisecond}

// Do calls fn until it returns an error that is not a 40001, the attempts
// are exhausted, or ctx is done. attempt starts at 1. The error of the last
// attempt is returned (wrapped with the attempt count once retries were
// exhausted, still matching IsSerializationFailure).
func Do(ctx context.Context, p Policy, fn func(attempt int) error) error {
	if p.MaxAttempts < 1 {
		p.MaxAttempts = 1
	}
	for attempt := 1; ; attempt++ {
		err := fn(attempt)
		if err == nil || !IsSerializationFailure(err) {
			return err
		}
		if attempt >= p.MaxAttempts {
			return fmt.Errorf("pgretry: still failing after %d attempts: %w", attempt, err)
		}
		if serr := sleep(ctx, p.backoff(attempt)); serr != nil {
			return fmt.Errorf("pgretry: gave up after %d attempts: %w (last error: %w)", attempt, serr, err)
		}
	}
}

// DoLogged is Do that makes its retries visible: work that needed more
// than one attempt logs one line when it ends (INFO when it then
// succeeded or was refused for a business reason, WARN when it then
// failed otherwise), and a 40001 that is still failing after
// p.MaxAttempts logs one ERROR. A business refusal is a domain error the
// API answers with 4xx (domain.ErrNotFound, domain.ErrConflict including
// the reasons of domain.NewConflict, domain.ErrInvalidArgument,
// domain.ErrInvalidCursor): under contention the retry typically reads the
// winner's write and refuses (the last seat is taken: 409), which is
// normal and must not raise a warning. Work that succeeds at
// the first attempt logs nothing, so contention shows up without a line
// per statement. op names the work ("notes.update", "transaction").
func DoLogged(ctx context.Context, p Policy, log *slog.Logger, op string, fn func(attempt int) error) error {
	attempts := 0
	err := Do(ctx, p, func(attempt int) error {
		attempts = attempt
		return fn(attempt)
	})
	attrs := []slog.Attr{slog.String("op", op), slog.Int("attempts", attempts)}
	switch {
	case IsSerializationFailure(err) && attempts >= max(p.MaxAttempts, 1):
		log.LogAttrs(ctx, slog.LevelError, "serialization conflict (SQLSTATE 40001): retries exhausted", append(attrs, slog.Any("error", err))...)
	case attempts <= 1:
	case err == nil:
		log.LogAttrs(ctx, slog.LevelInfo, "serialization conflict (SQLSTATE 40001) resolved by retrying", attrs...)
	case isBusinessRefusal(err):
		log.LogAttrs(ctx, slog.LevelInfo, "retried after a serialization conflict (SQLSTATE 40001), then refused for a business reason", append(attrs, slog.Any("error", err))...)
	default:
		log.LogAttrs(ctx, slog.LevelWarn, "retried after a serialization conflict (SQLSTATE 40001), then failed", append(attrs, slog.Any("error", err))...)
	}
	return err
}

// isBusinessRefusal reports whether err is a domain error that the API
// answers with 4xx: a normal outcome, not a fault.
func isBusinessRefusal(err error) bool {
	return errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrConflict) ||
		errors.Is(err, domain.ErrInvalidArgument) || errors.Is(err, domain.ErrInvalidCursor)
}

// backoff returns the sleep after the given failed attempt (1-based).
func (p Policy) backoff(attempt int) time.Duration {
	ceiling := p.BaseDelay
	for i := 1; i < attempt && ceiling < p.MaxDelay; i++ {
		ceiling *= 2
	}
	ceiling = min(ceiling, p.MaxDelay)
	if ceiling <= 0 {
		return 0
	}
	return rand.N(ceiling)
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
