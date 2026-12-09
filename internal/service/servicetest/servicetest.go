// Package servicetest provides deterministic replacements for the
// service.Clock and service.IDGenerator production defaults, for tests of
// services (internal/service) and of the full HTTP stack (internal/app).
package servicetest

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/service"
)

// Start is the initial time of NewClock. It is deliberately not normalized
// (not UTC, nanoseconds set), so a service that forgets
// domain.NormalizeTime is rejected by memory.Repo.
var Start = time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("JST", 9*3600))

// Clock is a manually advanced clock. Pass its Now method as a
// service.Clock. It is safe for concurrent use (a service method called
// from several goroutines reads it; a test may Advance it meanwhile), and
// it only moves when Advance is called.
type Clock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewClock returns a Clock at Start.
func NewClock() *Clock { return &Clock{now: Start} }

// Now returns the current time of the clock.
func (c *Clock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// IDs returns an IDGenerator yielding ID(1), ID(2), ... in call order. It
// is safe for concurrent use: every call returns a different ID, so a
// service method called from several goroutines (docs/agents/testing.md
// 「実 DB で service を確かめる」) never creates two rows with one ID. Which goroutine
// gets which ID is then up to the scheduler; sequential callers still get
// exactly ID(1), ID(2), ...
func IDs() service.IDGenerator {
	var n atomic.Int64
	return func() (uuid.UUID, error) {
		return ID(int(n.Add(1))), nil
	}
}

// ID returns a deterministic UUIDv7; ID(i) < ID(j) iff i < j, so a list
// (ID descending) returns ID(n), ..., ID(1).
func ID(i int) uuid.UUID {
	var u uuid.UUID
	ms := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() + int64(i)
	binary.BigEndian.PutUint64(u[:8], uint64(ms)<<16)
	u[6] = 0x70 // version 7
	u[8] = 0x80 // RFC 9562 variant
	return u
}
