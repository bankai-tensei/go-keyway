// Package job holds the handlers of asynchronous jobs and the typed
// registry that dispatches a queued message to them.
//
// One job = one payload type in internal/domain/job_<name>.go (a
// domain.JobPayload) + one handler here in <name>.go, of the form
//
//	// IndexNote handles domain.IndexNoteJob.
//	func IndexNote(svc *service.NoteService) func(context.Context, domain.IndexNoteJob) error {
//		return func(ctx context.Context, p domain.IndexNoteJob) error {
//			return svc.Index(ctx, p.NoteID)
//		}
//	}
//
// registered in internal/app/jobs.go (registerJobs). A handler receives
// the one service it calls (the
// generator's --service flag), not all of handler.Deps, so its dependency
// is visible in its signature. Handlers are thin like
// HTTP handlers: they call a service and return its error. A returned error
// (or a panic) makes the message be retried and, after the queue's
// maxReceiveCount, moved to its dead-letter queue, so handlers must be
// idempotent.
//
// This package knows nothing about SQS or Lambda: internal/platform/lambdaevent
// turns SQS records into Dispatch calls (depguard forbids net/http,
// internal/gen/api and aws-lambda-go here).
package job

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// Errors returned by Dispatch. Both mean that retrying the same message
// cannot succeed; the message ends in the dead-letter queue, where it can be
// inspected.
var (
	// ErrUnknownJob: no handler is registered for the message's job name.
	ErrUnknownJob = errors.New("unknown job")
	// ErrBadPayload: the message body does not decode into the job's payload type.
	ErrBadPayload = errors.New("undecodable job payload")
	// ErrNotImplemented: the handler is still the stub `go run ./tools/gen
	// job` wrote. It fails every message (which ends in the dead-letter
	// queue) instead of silently acknowledging it.
	ErrNotImplemented = errors.New("job handler not implemented")
)

// Handler handles one job whose payload type is T.
type Handler[T domain.JobPayload] func(ctx context.Context, payload T) error

// Registry maps job names to handlers. Build it with NewRegistry, register
// every handler with Register at startup, check Err, then call Dispatch.
// It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]func(ctx context.Context, body []byte) error
	errs     []error
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{handlers: map[string]func(context.Context, []byte) error{}}
}

// Register adds the handler of payload type T under T's JobName. A second
// handler for the same name, or an invalid name, is recorded and reported
// by Err (so registration stays one line per job).
func Register[T domain.JobPayload](r *Registry, h Handler[T]) {
	var zero T
	name := zero.JobName()
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case h == nil:
		r.errs = append(r.errs, fmt.Errorf("job %q: nil handler", name))
	case !domain.ValidJobName(name):
		r.errs = append(r.errs, fmt.Errorf("job %q (%T): name must match %s and be at most %d characters", name, zero, domain.JobNamePattern, domain.MaxJobNameLen))
	case r.handlers[name] != nil:
		r.errs = append(r.errs, fmt.Errorf("job %q (%T): registered twice", name, zero))
	default:
		r.handlers[name] = func(ctx context.Context, body []byte) error {
			var p T
			if err := decode(body, &p); err != nil {
				return fmt.Errorf("job %q: %w: %w", name, ErrBadPayload, err)
			}
			return h(ctx, p)
		}
	}
}

// decode unmarshals a JSON object. Unknown fields are ignored so a newer
// producer does not break an older worker.
func decode(body []byte, v any) error {
	if b := bytes.TrimSpace(body); len(b) == 0 || b[0] != '{' {
		return errors.New("body is not a JSON object")
	}
	return json.Unmarshal(body, v)
}

// Err reports every registration problem (nil if none).
func (r *Registry) Err() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return errors.Join(r.errs...)
}

// Has reports whether a handler is registered for name.
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.handlers[name] != nil
}

// Names returns the registered job names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.handlers))
	for n := range r.handlers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Dispatch decodes body into the payload type registered for name and
// calls its handler. It returns an error wrapping ErrUnknownJob or
// ErrBadPayload (both naming the job), or the handler's error.
func (r *Registry) Dispatch(ctx context.Context, name string, body []byte) error {
	r.mu.RLock()
	h := r.handlers[name]
	r.mu.RUnlock()
	if h == nil {
		return fmt.Errorf("job %q: %w (registered: %v)", name, ErrUnknownJob, r.Names())
	}
	return h(ctx, body)
}
