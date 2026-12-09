package servicetest

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIDsSequential(t *testing.T) {
	next := IDs()
	for i := 1; i <= 3; i++ {
		got, err := next()
		if err != nil || got != ID(i) {
			t.Fatalf("call %d = %s, %v; want ID(%d) = %s", i, got, err, i, ID(i))
		}
	}
}

// TestIDsConcurrent: concurrent callers get distinct IDs, exactly ID(1) ...
// ID(n) between them (run with -race: make test-contract does).
func TestIDsConcurrent(t *testing.T) {
	const n = 64
	next := IDs()
	got := make([]uuid.UUID, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { got[i], _ = next() })
	}
	wg.Wait()
	seen := map[uuid.UUID]bool{}
	for _, id := range got {
		seen[id] = true
	}
	for i := 1; i <= n; i++ {
		if !seen[ID(i)] {
			t.Errorf("ID(%d) not returned; got %d distinct IDs, want %d", i, len(seen), n)
		}
	}
}

func TestClockConcurrent(t *testing.T) {
	c := NewClock()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { _ = c.Now() })
		wg.Go(func() { c.Advance(time.Second) })
	}
	wg.Wait()
	if want := Start.Add(8 * time.Second); !c.Now().Equal(want) {
		t.Errorf("Now = %s, want %s", c.Now(), want)
	}
}
