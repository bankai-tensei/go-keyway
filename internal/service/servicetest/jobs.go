package servicetest

import (
	"context"
	"sync"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// Jobs is a service.JobEnqueuer that records the payloads it is given and
// runs nothing. Set Err to make every Enqueue fail. Safe for concurrent use.
type Jobs struct {
	Err error

	mu       sync.Mutex
	enqueued []domain.JobPayload
}

// Enqueue records p and returns j.Err.
func (j *Jobs) Enqueue(_ context.Context, p domain.JobPayload) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Err != nil {
		return j.Err
	}
	j.enqueued = append(j.enqueued, p)
	return nil
}

// Enqueued returns the payloads enqueued so far, in order.
func (j *Jobs) Enqueued() []domain.JobPayload {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]domain.JobPayload(nil), j.enqueued...)
}
