//go:build contract

package pg

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
)

// counterTable is a scratch table for the transaction tests. It is not a
// resource and has no migration.
const counterTable = "tx_counter"

func setupCounter(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+counterTable+` (id integer PRIMARY KEY, n bigint NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := resetTable(counterTable)(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO `+counterTable+` (id, n) VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
}

func counter(t *testing.T) int64 {
	t.Helper()
	var n int64
	if err := testPool.QueryRow(t.Context(), `SELECT n FROM `+counterTable+` WHERE id = 1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// raise40001 makes the server itself return SQLSTATE 40001.
const raise40001 = `DO $$ BEGIN RAISE EXCEPTION 'injected conflict' USING ERRCODE = '40001'; END $$`

// TestRunRetriesSerializationFailure provokes a real 40001: two REPEATABLE
// READ transactions read the same row, then both update it. Postgres lets
// the first commit and fails the second with "could not serialize access
// due to concurrent update"; Run must roll the loser back and run its fn
// again, so that both increments land.
func TestRunRetriesSerializationFailure(t *testing.T) {
	setupCounter(t)
	ctx := t.Context()

	var (
		bothRead sync.WaitGroup
		done     sync.WaitGroup
		calls    [2]atomic.Int32
		errs     [2]error
	)
	bothRead.Add(2)
	done.Add(2)
	for i := range 2 {
		go func() {
			defer done.Done()
			errs[i] = testDB.Run(ctx, func(ctx context.Context) error {
				attempt := calls[i].Add(1)
				return testDB.do(ctx, "counter.increment", func(q Querier) error {
					var n int64
					if err := q.QueryRow(ctx, `SELECT n FROM `+counterTable+` WHERE id = 1`).Scan(&n); err != nil {
						return err
					}
					if attempt == 1 {
						// Both snapshots are taken before either writes.
						bothRead.Done()
						bothRead.Wait()
					}
					_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = $1 WHERE id = 1`, n+1)
					return err
				})
			})
		}()
	}
	done.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("Run %d = %v, want nil (the 40001 must be retried)", i, err)
		}
	}
	c0, c1 := calls[0].Load(), calls[1].Load()
	winnerOnce := c0 == 1 && c1 >= 2 || c1 == 1 && c0 >= 2
	if !winnerOnce {
		t.Errorf("fn calls = %d and %d; want the winner to run once and the loser more than once", c0, c1)
	}
	if got := counter(t); got != 2 {
		t.Errorf("counter = %d, want 2 (a lost update means the conflict was not detected)", got)
	}
}

// TestRunWithoutRetryLosesTheRace shows what the retry protects against:
// with a single attempt the loser fails with 40001, and it is not mapped to
// domain.ErrConflict.
func TestRunWithoutRetryLosesTheRace(t *testing.T) {
	setupCounter(t)
	ctx := t.Context()
	db := &DB{pool: testPool, retry: pgretry.Policy{MaxAttempts: 1}}

	var bothRead, done sync.WaitGroup
	var errs [2]error
	bothRead.Add(2)
	done.Add(2)
	for i := range 2 {
		go func() {
			defer done.Done()
			errs[i] = db.Run(ctx, func(ctx context.Context) error {
				return db.do(ctx, "counter.increment", func(q Querier) error {
					var n int64
					if err := q.QueryRow(ctx, `SELECT n FROM `+counterTable+` WHERE id = 1`).Scan(&n); err != nil {
						return err
					}
					bothRead.Done()
					bothRead.Wait()
					_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = $1 WHERE id = 1`, n+1)
					return err
				})
			})
		}()
	}
	done.Wait()

	failed := 0
	for _, err := range errs {
		if err == nil {
			continue
		}
		failed++
		if !pgretry.IsSerializationFailure(err) {
			t.Errorf("err = %v, want SQLSTATE 40001", err)
		}
		if errors.Is(err, domain.ErrConflict) {
			t.Errorf("err = %v matches domain.ErrConflict; 40001 is a retryable race, not a conflict", err)
		}
	}
	if failed != 1 {
		t.Errorf("%d transactions failed, want exactly 1: %v", failed, errs)
	}
}

// TestDoRetriesOutsideTransaction: without a transaction on the context,
// the helper retries a single statement that fails with 40001.
func TestDoRetriesOutsideTransaction(t *testing.T) {
	setupCounter(t)
	ctx := t.Context()
	calls := 0
	err := testDB.do(ctx, "counter.increment", func(q Querier) error {
		calls++
		if calls == 1 {
			_, err := q.Exec(ctx, raise40001)
			return err
		}
		_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = n + 1 WHERE id = 1`)
		return err
	})
	if err != nil || calls != 2 {
		t.Fatalf("do = %v after %d calls; want nil after 2", err, calls)
	}
	if got := counter(t); got != 1 {
		t.Errorf("counter = %d, want 1", got)
	}
}

// TestDoInsideRunDoesNotRetry: inside a transaction the helper returns the
// 40001 at once (the transaction is aborted) and Run retries fn as a whole.
func TestDoInsideRunDoesNotRetry(t *testing.T) {
	setupCounter(t)
	ctx := t.Context()
	runCalls, doCalls := 0, 0
	err := testDB.Run(ctx, func(ctx context.Context) error {
		runCalls++
		return testDB.do(ctx, "counter.increment", func(q Querier) error {
			doCalls++
			if runCalls == 1 {
				_, err := q.Exec(ctx, raise40001)
				return err
			}
			_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = n + 1 WHERE id = 1`)
			return err
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if runCalls != 2 || doCalls != 2 {
		t.Errorf("Run fn calls = %d, do fn calls = %d; want 2 and 2 (one per transaction attempt)", runCalls, doCalls)
	}
	if got := counter(t); got != 1 {
		t.Errorf("counter = %d, want 1", got)
	}
}

func TestDoGivesUpAfterMaxAttempts(t *testing.T) {
	var logs strings.Builder
	db := &DB{pool: testPool, retry: pgretry.Policy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		log: slog.New(slog.NewTextHandler(&logs, nil))}
	calls := 0
	err := db.do(t.Context(), "always.conflicts", func(q Querier) error {
		calls++
		_, err := q.Exec(t.Context(), raise40001)
		return err
	})
	if calls != 3 || !pgretry.IsSerializationFailure(err) || errors.Is(err, domain.ErrConflict) {
		t.Fatalf("calls = %d, err = %v; want 3 calls and an unmapped 40001", calls, err)
	}
	if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "level=ERROR") ||
		!strings.Contains(got, "retries exhausted") || !strings.Contains(got, "op=always.conflicts attempts=3") {
		t.Errorf("logs = %q, want one ERROR line with op and attempts", got)
	}
}

// Retries are visible: work that succeeded after retrying logs one line
// with its attempt count; work that succeeded at once logs nothing.
func TestRetriesAreLogged(t *testing.T) {
	var logs strings.Builder
	db := &DB{pool: testPool, retry: pgretry.Policy{MaxAttempts: 5, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
		log: slog.New(slog.NewTextHandler(&logs, nil))}
	calls := 0
	if err := db.Run(t.Context(), func(ctx context.Context) error {
		calls++
		return db.do(ctx, "flaky.op", func(q Querier) error {
			if calls < 3 {
				_, err := q.Exec(ctx, raise40001)
				return err
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.do(t.Context(), "steady.op", func(Querier) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "level=INFO") ||
		!strings.Contains(got, "resolved by retrying") || !strings.Contains(got, "op=transaction attempts=3") {
		t.Errorf("logs = %q, want one INFO line for the transaction with attempts=3", got)
	}
}

// A business refusal after a retry (the retry read the winner's write and
// the service refused: 409, 404, 400) is normal under contention and logs
// at INFO; any other failure after a retry logs at WARN. Outside a
// transaction the statement's error is mapped before the log decides, so a
// missing row (pgx.ErrNoRows → domain.ErrNotFound) is a refusal too.
func TestRefusalAfterRetryIsLoggedAtInfo(t *testing.T) {
	setupCounter(t)
	errSoldOut := domain.NewConflict("sold_out", "Every seat is taken.")
	errBoom := errors.New("boom")
	for _, tt := range []struct {
		name      string
		run       func(db *DB) error
		wantLevel string
		wantMsg   string
		wantOp    string
	}{
		{"transaction refused with a conflict reason", func(db *DB) error {
			calls := 0
			return db.Run(t.Context(), func(ctx context.Context) error {
				calls++
				return db.do(ctx, "seats.take", func(q Querier) error {
					if calls == 1 {
						_, err := q.Exec(ctx, raise40001)
						return err
					}
					return errSoldOut
				})
			})
		}, "level=INFO", "then refused for a business reason", "op=transaction attempts=2"},
		{"statement finds no row", func(db *DB) error {
			calls := 0
			return db.do(t.Context(), "counter.get", func(q Querier) error {
				calls++
				if calls == 1 {
					_, err := q.Exec(t.Context(), raise40001)
					return err
				}
				var n int64
				return q.QueryRow(t.Context(), `SELECT n FROM `+counterTable+` WHERE id = 2`).Scan(&n)
			})
		}, "level=INFO", "then refused for a business reason", "op=counter.get attempts=2"},
		{"transaction fails otherwise", func(db *DB) error {
			calls := 0
			return db.Run(t.Context(), func(ctx context.Context) error {
				calls++
				if calls == 1 {
					return db.do(ctx, "flaky.op", func(q Querier) error {
						_, err := q.Exec(ctx, raise40001)
						return err
					})
				}
				return errBoom
			})
		}, "level=WARN", "then failed", "op=transaction attempts=2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs strings.Builder
			db := &DB{pool: testPool, retry: pgretry.Policy{MaxAttempts: 5, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
				log: slog.New(slog.NewTextHandler(&logs, nil))}
			if err := tt.run(db); err == nil {
				t.Fatal("err = nil, want the refusal or failure")
			}
			if got := logs.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, tt.wantLevel) ||
				!strings.Contains(got, tt.wantMsg) || !strings.Contains(got, tt.wantOp) {
				t.Errorf("logs = %q, want one line with %s, %q and %s", got, tt.wantLevel, tt.wantMsg, tt.wantOp)
			}
		})
	}
}

func TestRunRollsBackOnError(t *testing.T) {
	setupCounter(t)
	errBoom := errors.New("boom")
	err := testDB.Run(t.Context(), func(ctx context.Context) error {
		if err := testDB.do(ctx, "counter.set", func(q Querier) error {
			_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = 42 WHERE id = 1`)
			return err
		}); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Run = %v, want errBoom", err)
	}
	if got := counter(t); got != 0 {
		t.Errorf("counter = %d, want 0 (rolled back)", got)
	}
}

func TestRunRollsBackOnPanic(t *testing.T) {
	setupCounter(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Run swallowed the panic")
			}
		}()
		_ = testDB.Run(t.Context(), func(ctx context.Context) error {
			_ = testDB.do(ctx, "counter.set", func(q Querier) error {
				_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = 42 WHERE id = 1`)
				return err
			})
			panic("boom")
		})
	}()
	if got := counter(t); got != 0 {
		t.Errorf("counter = %d, want 0 (rolled back)", got)
	}
}

// TestRunNestedJoins: a Run inside fn joins the outer transaction, so an
// error in the outer fn rolls back the inner work too.
func TestRunNestedJoins(t *testing.T) {
	setupCounter(t)
	errBoom := errors.New("boom")
	err := testDB.Run(t.Context(), func(ctx context.Context) error {
		outer, _ := txFrom(ctx)
		if err := testDB.Run(ctx, func(ctx context.Context) error {
			if inner, _ := txFrom(ctx); inner != outer {
				t.Error("nested Run started a new transaction")
			}
			return testDB.do(ctx, "counter.set", func(q Querier) error {
				_, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = 7 WHERE id = 1`)
				return err
			})
		}); err != nil {
			return err
		}
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Fatalf("Run = %v, want errBoom", err)
	}
	if got := counter(t); got != 0 {
		t.Errorf("counter = %d, want 0 (inner work rolled back with the outer transaction)", got)
	}
}

func TestErrorMapping(t *testing.T) {
	setupCounter(t)
	ctx := t.Context()

	err := testDB.do(ctx, "counter.create", func(q Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO `+counterTable+` (id, n) VALUES (1, 0)`)
		return err
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate key: err = %v, want domain.ErrConflict", err)
	}

	err = testDB.do(ctx, "counter.get", func(q Querier) error {
		var n int64
		return q.QueryRow(ctx, `SELECT n FROM `+counterTable+` WHERE id = 2`).Scan(&n)
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("no row: err = %v, want domain.ErrNotFound", err)
	}

	err = testDB.doAffecting(ctx, "counter.update", func(q Querier) (int64, error) {
		tag, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = 1 WHERE id = 2`)
		return tag.RowsAffected(), err
	})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("zero rows affected: err = %v, want domain.ErrNotFound", err)
	}

	err = testDB.doAffecting(ctx, "counter.update", func(q Querier) (int64, error) {
		tag, err := q.Exec(ctx, `UPDATE `+counterTable+` SET n = 1 WHERE id = 1`)
		return tag.RowsAffected(), err
	})
	if err != nil {
		t.Errorf("one row affected: err = %v, want nil", err)
	}

	// A conflict inside a transaction is mapped too, and fails the Run.
	err = testDB.Run(ctx, func(ctx context.Context) error {
		return testDB.do(ctx, "counter.create", func(q Querier) error {
			_, err := q.Exec(ctx, `INSERT INTO `+counterTable+` (id, n) VALUES (1, 0)`)
			return err
		})
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate key in Run: err = %v, want domain.ErrConflict", err)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("err = %v must not match pgx.ErrNoRows", err)
	}
}
