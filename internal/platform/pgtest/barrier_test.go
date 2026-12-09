package pgtest

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestBarrierHoldsTheFirstN: nobody passes before the n-th call arrives,
// then everybody does, and later calls (retries) do not wait.
func TestBarrierHoldsTheFirstN(t *testing.T) {
	const n = 4
	b := NewBarrier(t, n)
	b.timeout = time.Minute // must not matter
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range n - 1 {
		wg.Go(func() {
			b.Wait(t.Context())
			passed.Add(1)
		})
	}
	waitArrived(t, b, n-1)
	if p := passed.Load(); p != 0 {
		t.Fatalf("%d calls passed before the %d-th arrived", p, n)
	}
	b.Wait(t.Context()) // the n-th: releases everyone, returns at once
	wg.Wait()
	if !b.Met() {
		t.Error("Met = false after n arrivals")
	}
	b.Wait(t.Context()) // a retry: must not block
}

// TestBarrierTimesOut: when fewer than n arrive (the others are blocked
// before the barrier, e.g. on a row lock), the barrier opens anyway.
func TestBarrierTimesOut(t *testing.T) {
	b := NewBarrier(t, 3)
	b.timeout = 20 * time.Millisecond
	b.Wait(t.Context()) // returns after the timeout
	if b.Met() {
		t.Error("Met = true with 1 of 3 arrivals")
	}
	b.Wait(t.Context()) // open for good
}

func waitArrived(t *testing.T, b *Barrier, n int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		b.mu.Lock()
		a := b.arrived
		b.mu.Unlock()
		if a == n {
			return
		}
	}
	t.Fatalf("%d calls did not arrive", n)
}
