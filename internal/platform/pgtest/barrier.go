package pgtest

import (
	"context"
	"sync"
	"testing"
	"time"
)

// BarrierTimeout is how long a Barrier holds the calls that have arrived
// when fewer than n arrive: counted from the first arrival.
const BarrierTimeout = 3 * time.Second

// Barrier forces the interleaving a service-level concurrency test is
// about (docs/agents/testing.md 「実 DB で service を確かめる」): every transaction has
// done its read before any of them writes. Goroutines released together
// rarely interleave like that on their own, so a test without a barrier
// passes even when the guard it is meant to check (the write to the
// parent row, docs/agents/transactions.md) is missing.
//
// Wrap a repository method that each transaction calls once, after the
// read its decision depends on (or on that read itself), and call Wait
// after the inner call returns, error or not:
//
//	type heldRooms struct {
//		service.RoomRepository
//		b *pgtest.Barrier
//	}
//
//	func (r heldRooms) Get(ctx context.Context, id uuid.UUID) (domain.Room, error) {
//		room, err := r.RoomRepository.Get(ctx, id)
//		r.b.Wait(ctx)
//		return room, err
//	}
//
// Only the first n calls wait, until all n have arrived; every later call
// returns at once. So the attempt that pg.DB.Run retries after a 40001
// (which calls the method again) does not wait a second time.
//
// It never deadlocks a correct implementation:
//   - On Postgres a read takes no row lock, so a transaction that has only
//     read cannot block another one on its way to the barrier. The
//     conflict appears after the release, at the write (40001, retried by
//     Run, without the barrier).
//   - A transaction that writes BEFORE the wrapped call (it updates the
//     parent row first) holds that row lock while it waits, and the others
//     block on the lock before they reach the barrier. Then fewer than n
//     arrive, and after BarrierTimeout the barrier opens for everyone: the
//     transactions were serialized by the lock, which is also correct. Met
//     reports false in that case.
//   - Wait also returns when ctx is done.
//
// n must not exceed the connections the transactions can hold at once
// (MaxConns for Pool): a transaction waiting for a connection never
// arrives (the barrier then opens at the timeout). A Barrier is for one
// burst of calls: build the service (or the wrapper) for the concurrent
// part only, so setup calls (creating the rows) do not count as arrivals.
type Barrier struct {
	t       testing.TB
	n       int
	timeout time.Duration // BarrierTimeout; shorter in this package's tests
	mu      sync.Mutex
	arrived int
	met     bool
	done    bool // the test has ended: log nothing
	open    chan struct{}
	timer   *time.Timer
}

// NewBarrier returns a Barrier for the first n calls of Wait.
func NewBarrier(t testing.TB, n int) *Barrier {
	t.Helper()
	if n < 1 {
		t.Fatalf("pgtest.NewBarrier: n = %d, want at least 1", n)
	}
	b := &Barrier{t: t, n: n, timeout: BarrierTimeout, open: make(chan struct{})}
	t.Cleanup(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.done = true
		b.release()
	})
	return b
}

// Wait blocks the first n calls until n calls have arrived, BarrierTimeout
// has passed since the first one, or ctx is done. Every later call
// returns at once.
func (b *Barrier) Wait(ctx context.Context) {
	b.mu.Lock()
	if b.isOpen() {
		b.mu.Unlock()
		return
	}
	b.arrived++
	if b.arrived == b.n {
		b.met = true
		b.release()
		b.mu.Unlock()
		return
	}
	if b.arrived == 1 {
		b.timer = time.AfterFunc(b.timeout, b.expire)
	}
	b.mu.Unlock()
	select {
	case <-b.open:
	case <-ctx.Done():
	}
}

// Met reports whether all n calls arrived before the timeout, that is,
// whether the interleaving was forced. False means the transactions were
// serialized before the barrier (a lock taken by a write before the
// wrapped call), or fewer than n calls were made.
func (b *Barrier) Met() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.met
}

// expire opens the barrier when fewer than n calls arrived in time.
func (b *Barrier) expire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.isOpen() {
		return
	}
	if !b.done {
		b.t.Logf("pgtest.Barrier: %d of %d calls arrived within %s; released them (serialized before the barrier?)", b.arrived, b.n, b.timeout)
	}
	b.release()
}

// release opens the barrier for good. Call it with mu held.
func (b *Barrier) release() {
	if b.isOpen() {
		return
	}
	if b.timer != nil {
		b.timer.Stop()
	}
	close(b.open)
}

func (b *Barrier) isOpen() bool {
	select {
	case <-b.open:
		return true
	default:
		return false
	}
}
