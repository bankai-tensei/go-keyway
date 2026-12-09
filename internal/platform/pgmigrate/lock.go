package pgmigrate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
)

// The lock is the single row id = 1 of schema_migrations_lock. All times
// come from the database clock (now()), so runners on hosts with skewed
// clocks agree on staleness.

const lockID = 1

func defaultOwner() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown-host"
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s/pid-%d/%s", host, os.Getpid(), hex.EncodeToString(b))
}

// LockHolder describes the current lock row.
type LockHolder struct {
	Owner       string
	AcquiredAt  time.Time
	HeartbeatAt time.Time
}

// Lock acquires the migration lock, waiting up to Options.LockWait. A lock
// whose heartbeat is older than Options.StaleAfter is taken over.
func (d *driver) Lock() error {
	ctx := d.context()
	deadline := time.Now().Add(d.opts.LockWait)
	poll := min(time.Second, max(d.opts.LockWait/20, 50*time.Millisecond))
	for {
		got, holder, err := d.tryLock(ctx)
		if err != nil {
			return fmt.Errorf("pgmigrate: lock: %w", err)
		}
		if got {
			d.startHeartbeat()
			return nil
		}
		if time.Now().After(deadline) {
			if holder == nil {
				return fmt.Errorf("pgmigrate: %w after waiting %s", database.ErrLocked, d.opts.LockWait)
			}
			return fmt.Errorf("pgmigrate: %w: held by %q since %s (last heartbeat %s) and not released within %s. "+
				"If that runner is still working, try again later. If it died, the lock is taken over automatically once its heartbeat is older than %s, "+
				"or remove it now with `migrate unlock`",
				database.ErrLocked, holder.Owner, holder.AcquiredAt.Format(time.RFC3339), holder.HeartbeatAt.Format(time.RFC3339),
				d.opts.LockWait, d.opts.StaleAfter)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pgmigrate: lock: %w", ctx.Err())
		case <-time.After(poll):
		}
	}
}

// tryLock makes one attempt: insert the row, or take over a stale one.
// It returns the current holder when the lock is busy.
func (d *driver) tryLock(ctx context.Context) (bool, *LockHolder, error) {
	var inserted bool
	err := d.retry(ctx, func() error {
		tag, err := d.pool.Exec(ctx,
			`INSERT INTO `+lockTable+` (id, owner, acquired_at, heartbeat_at) VALUES ($1, $2, now(), now()) ON CONFLICT (id) DO NOTHING`,
			lockID, d.opts.Owner)
		inserted = tag.RowsAffected() == 1
		return err
	})
	if err != nil || inserted {
		return inserted, nil, err
	}

	var (
		h     LockHolder
		stale bool
	)
	err = d.retry(ctx, func() error {
		return d.pool.QueryRow(ctx,
			`SELECT owner, acquired_at, heartbeat_at, heartbeat_at < now() - $2::float8 * interval '1 second' FROM `+lockTable+` WHERE id = $1`,
			lockID, d.opts.StaleAfter.Seconds()).Scan(&h.Owner, &h.AcquiredAt, &h.HeartbeatAt, &stale)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil // released in between: the next attempt inserts
	}
	if err != nil {
		return false, nil, err
	}
	if h.Owner == d.opts.Owner {
		return true, nil, nil
	}
	if !stale {
		return false, &h, nil
	}

	// Take over, but only if the row is still the stale one we saw: two
	// runners racing for the same stale lock cannot both win.
	var took bool
	err = d.retry(ctx, func() error {
		tag, err := d.pool.Exec(ctx,
			`UPDATE `+lockTable+` SET owner = $2, acquired_at = now(), heartbeat_at = now() WHERE id = $1 AND owner = $3 AND heartbeat_at = $4`,
			lockID, d.opts.Owner, h.Owner, h.HeartbeatAt)
		took = tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return false, nil, err
	}
	if took {
		d.log.WarnContext(ctx, "took over a stale migration lock",
			slog.String("previous_owner", h.Owner),
			slog.Time("previous_heartbeat", h.HeartbeatAt),
			slog.Duration("stale_after", d.opts.StaleAfter))
	}
	return took, &h, nil
}

// Unlock releases the lock if this runner still holds it.
func (d *driver) Unlock() error {
	ctx := d.context()
	lost := d.stopHeartbeat()
	var released bool
	err := d.retry(ctx, func() error {
		tag, err := d.pool.Exec(ctx, `DELETE FROM `+lockTable+` WHERE id = $1 AND owner = $2`, lockID, d.opts.Owner)
		released = tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return fmt.Errorf("pgmigrate: unlock: %w", err)
	}
	if lost != nil {
		return lost // already reported by the statement it stopped
	}
	if !released {
		// Every statement and version write before this one checked that
		// the lock was held, so the lock went after the work was done.
		d.log.WarnContext(ctx, "the migration lock was already gone at release (taken over or removed after the last statement)",
			slog.String("owner", d.opts.Owner))
	}
	return nil
}

// ErrLockLost means this runner's migration lock was taken over or removed
// while it was held: its heartbeat was older than StaleAfter (a frozen
// Lambda, a network outage) and another runner took over, or someone ran
// `migrate unlock`. The runner stops before its next statement and never
// records a version without holding the lock, so two runners never apply
// migrations one after the other's back. Match it with errors.Is.
var ErrLockLost = errors.New("this runner lost the migration lock")

// lockLostError is the ErrLockLost a runner reports, with how it noticed.
type lockLostError struct {
	how        string
	staleAfter time.Duration
}

func (e *lockLostError) Error() string {
	return fmt.Sprintf("%v (%s): its row in %s is no longer this runner's — taken over after a heartbeat older than %s, "+
		"or removed with `migrate unlock` — so it stopped before its next statement", ErrLockLost, e.how, lockTable, e.staleAfter)
}

func (e *lockLostError) Is(target error) bool { return target == ErrLockLost }

func (d *driver) lostError(how string) error {
	return &lockLostError{how: how, staleAfter: d.opts.StaleAfter}
}

// refreshLock moves this runner's heartbeat forward and reports whether it
// still owns the lock row. q is the pool, or the transaction that must
// commit only while the lock is held (SetVersion).
func (d *driver) refreshLock(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}) (bool, error) {
	tag, err := q.Exec(ctx, `UPDATE `+lockTable+` SET heartbeat_at = now() WHERE id = $1 AND owner = $2`, lockID, d.opts.Owner)
	return tag.RowsAffected() == 1, err
}

// workContext is the context for statements run under the lock: the
// Runner call's context, also cancelled (with a lockLostError cause) as
// soon as the heartbeat finds the lock lost, which aborts the statement
// in flight.
func (d *driver) workContext() context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.held != nil {
		return d.held.ctx
	}
	return d.ctx
}

// markLost records that the lock is gone and cancels the work context.
func (d *driver) markLost(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.held != nil {
		d.held.cancel(err)
	}
}

// lost returns the lockLostError that cancelled ctx, or nil.
func lost(ctx context.Context) error {
	if cause := context.Cause(ctx); errors.Is(cause, ErrLockLost) {
		return cause
	}
	return nil
}

// ensureHeld checks, right before a migration statement, that this runner
// still owns the lock. The heartbeat alone is not enough: after a freeze
// longer than StaleAfter the next statement would run before the next
// tick notices the takeover.
func (d *driver) ensureHeld(ctx context.Context) error {
	if err := lost(ctx); err != nil {
		return err
	}
	var held bool
	err := d.retry(ctx, func() error {
		var err error
		held, err = d.refreshLock(ctx, d.pool)
		return err
	})
	if err != nil {
		if lerr := lost(ctx); lerr != nil {
			return lerr
		}
		return fmt.Errorf("pgmigrate: check the migration lock: %w", err)
	}
	if !held {
		err := d.lostError("found before running a migration statement")
		d.markLost(err)
		return err
	}
	return nil
}

// forceUnlock removes the lock row whoever holds it and returns the holder
// it removed (nil if there was none).
func (d *driver) forceUnlock(ctx context.Context) (*LockHolder, error) {
	var h LockHolder
	err := d.retry(ctx, func() error {
		return d.pool.QueryRow(ctx,
			`DELETE FROM `+lockTable+` WHERE id = $1 RETURNING owner, acquired_at, heartbeat_at`, lockID).
			Scan(&h.Owner, &h.AcquiredAt, &h.HeartbeatAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pgmigrate: unlock: %w", err)
	}
	return &h, nil
}

func (d *driver) retry(ctx context.Context, fn func() error) error {
	return pgretry.Do(ctx, d.opts.Retry, func(int) error { return fn() })
}

// lockState exists while this driver holds the lock: the heartbeat
// goroutine and the work context it cancels when the lock is lost.
type lockState struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	stop   chan struct{}
	done   chan struct{}
}

// startHeartbeat refreshes heartbeat_at every StaleAfter/4 while the lock
// is held. When the row is no longer this runner's, or no refresh has
// succeeded for StaleAfter (another runner may have taken over by now),
// it cancels the work context with a lockLostError.
func (d *driver) startHeartbeat() {
	_ = d.stopHeartbeat() // none is running: Lock is called only while unlocked
	work, cancel := context.WithCancelCause(d.context())
	hb := &lockState{ctx: work, cancel: cancel, stop: make(chan struct{}), done: make(chan struct{})}
	d.mu.Lock()
	d.held = hb
	d.mu.Unlock()
	// Detached from the call's cancellation; stopped by Unlock/Close.
	ctx := context.WithoutCancel(d.context())
	interval := d.opts.StaleAfter / 4
	go func() {
		defer close(hb.done)
		t := time.NewTicker(interval)
		defer t.Stop()
		lastOK := time.Now()
		for {
			select {
			case <-hb.stop:
				return
			case <-t.C:
			}
			var held bool
			err := d.retry(ctx, func() error {
				var err error
				held, err = d.refreshLock(ctx, d.pool)
				return err
			})
			switch {
			case err != nil && time.Since(lastOK) >= d.opts.StaleAfter:
				d.log.ErrorContext(ctx, "migration lock heartbeat failed for longer than the stale threshold; stopping",
					slog.Duration("stale_after", d.opts.StaleAfter), slog.Any("error", err))
				hb.cancel(d.lostError(fmt.Sprintf("no heartbeat succeeded for %s: %v", d.opts.StaleAfter, err)))
				return
			case err != nil:
				d.log.WarnContext(ctx, "migration lock heartbeat failed", slog.Any("error", err))
			case !held:
				d.log.ErrorContext(ctx, "migration lock was taken over or removed while held; stopping before the next statement",
					slog.String("owner", d.opts.Owner))
				hb.cancel(d.lostError("found by the heartbeat"))
				return
			default:
				lastOK = time.Now()
			}
		}
	}()
}

// stopHeartbeat stops the heartbeat and returns the lockLostError if the
// lock was lost while held.
func (d *driver) stopHeartbeat() error {
	d.mu.Lock()
	hb := d.held
	d.held = nil
	d.mu.Unlock()
	if hb == nil {
		return nil
	}
	close(hb.stop)
	<-hb.done
	err := lost(hb.ctx)
	hb.cancel(nil)
	return err
}
