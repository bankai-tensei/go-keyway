// Package logger builds the application's *slog.Logger and carries the
// request ID on a context.Context.
//
// There is no global logger: build one with New in cmd/*, pass it to
// internal/app, and from there explicitly to whatever needs it. Every
// record logged with a context that carries a request ID (see WithRequestID)
// gets a top-level "request_id" attribute.
package logger

import (
	"context"
	"io"
	"log/slog"
)

// RequestIDKey is the attribute name used for the request ID in every log
// record. The same name is used in problem+json bodies.
const RequestIDKey = "request_id"

// New returns a JSON logger writing to w at the given level. Records logged
// through the *Context methods (InfoContext, ErrorContext, ...) include the
// request ID found on the context.
func New(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(NewRequestIDHandler(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})))
}

type requestIDKey struct{}

// WithRequestID returns a copy of ctx carrying the request ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns the request ID carried by ctx, or "" if there is none.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// RequestIDHandler wraps a slog.Handler and adds the request ID from the
// record's context as the "request_id" attribute.
//
// Note: if the logger was derived with WithGroup, the attribute is added
// inside that group (slog offers no way back to the top level). Prefer
// With(...) attributes over groups for request-scoped loggers.
type RequestIDHandler struct {
	inner slog.Handler
}

// NewRequestIDHandler wraps inner.
func NewRequestIDHandler(inner slog.Handler) *RequestIDHandler {
	return &RequestIDHandler{inner: inner}
}

// Enabled implements slog.Handler.
func (h *RequestIDHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

// Handle implements slog.Handler.
func (h *RequestIDHandler) Handle(ctx context.Context, r slog.Record) error {
	if id := RequestID(ctx); id != "" {
		r = r.Clone()
		r.AddAttrs(slog.String(RequestIDKey, id))
	}
	return h.inner.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (h *RequestIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &RequestIDHandler{inner: h.inner.WithAttrs(attrs)}
}

// WithGroup implements slog.Handler.
func (h *RequestIDHandler) WithGroup(name string) slog.Handler {
	return &RequestIDHandler{inner: h.inner.WithGroup(name)}
}
