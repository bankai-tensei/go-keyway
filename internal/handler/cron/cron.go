// Package cron holds the handlers of scheduled tasks and the registry that
// dispatches a schedule's invocation to them.
//
// One cron = one handler here in <name>.go, of the form
//
//	// Cleanup deletes the notes past their retention period.
//	func Cleanup(svc *service.NoteService) Handler {
//		return func(ctx context.Context, ev Event) error {
//			return svc.DeleteExpired(ctx, ev.ScheduledTime)
//		}
//	}
//
// A handler receives the one service it calls (the generator's --service
// flag), not all of
// handler.Deps. It is registered by name in internal/app/cron.go
// (registerCrons), plus one
// schedule in infra/stack.go (k.addCron("<name>", "<expression>")). The
// name is the contract between the two; a test in internal/app checks that
// both lists match. Handlers are thin: they call a service and return its
// error. Scheduler invokes the cron function asynchronously, so an error
// makes Lambda run the handler again (cronLambdaRetryAttempts in
// infra/stack.go), then sends the run to the cron DLQ; Scheduler may also
// redeliver an event. Handlers must be idempotent.
//
// This package knows nothing about Lambda or EventBridge:
// internal/platform/lambdaevent decodes the schedule's input into a
// Dispatch call (depguard forbids net/http, internal/gen/api and
// aws-lambda-go here).
package cron

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

var (
	// ErrUnknownCron: no handler is registered under the invoked name.
	ErrUnknownCron = errors.New("unknown cron")
	// ErrNotImplemented: the handler is still the stub `go run ./tools/gen
	// cron` wrote. It fails every invocation (Scheduler retries, then gives
	// up) instead of silently doing nothing.
	ErrNotImplemented = errors.New("cron handler not implemented")
)

// Event is one invocation of a cron.
type Event struct {
	// Name is the cron's name.
	Name string
	// ScheduledTime is the time the invocation was scheduled for (UTC), not
	// the time it runs: a retried invocation keeps it. Compute cut-offs from
	// it rather than from the current time so a retry does the same work.
	ScheduledTime time.Time
}

// Handler handles one invocation of a cron.
type Handler func(ctx context.Context, ev Event) error

// Registry maps cron names to handlers. Register every handler at startup,
// check Err, then call Dispatch. It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
	errs     []error
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{handlers: map[string]Handler{}}
}

// Register adds h under name. A duplicate or invalid name, or a nil
// handler, is recorded and reported by Err (so registration stays one line
// per cron).
func (r *Registry) Register(name string, h Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case h == nil:
		r.errs = append(r.errs, fmt.Errorf("cron %q: nil handler", name))
	case !domain.ValidJobName(name):
		r.errs = append(r.errs, fmt.Errorf("cron %q: name must match %s and be at most %d characters", name, domain.JobNamePattern, domain.MaxJobNameLen))
	case r.handlers[name] != nil:
		r.errs = append(r.errs, fmt.Errorf("cron %q: registered twice", name))
	default:
		r.handlers[name] = h
	}
}

// Err reports every registration problem (nil if none).
func (r *Registry) Err() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return errors.Join(r.errs...)
}

// Names returns the registered cron names, sorted.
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

// Dispatch runs the cron registered under name. scheduledTime is converted
// to UTC. An unregistered name returns an error wrapping ErrUnknownCron.
func (r *Registry) Dispatch(ctx context.Context, name string, scheduledTime time.Time) error {
	r.mu.RLock()
	h := r.handlers[name]
	r.mu.RUnlock()
	if h == nil {
		return fmt.Errorf("cron %q: %w (registered: %v)", name, ErrUnknownCron, r.Names())
	}
	return h(ctx, Event{Name: name, ScheduledTime: scheduledTime.UTC()})
}
