// Package httpmw holds generic net/http middleware. It knows nothing about
// the API's error format: middleware that must write an error response
// takes an ErrorWriter, which internal/app wires to internal/apperr.
package httpmw

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/platform/lambdahttp"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// Middleware wraps an http.Handler.
type Middleware = func(http.Handler) http.Handler

// ErrorWriter writes an error response for err.
type ErrorWriter = func(w http.ResponseWriter, r *http.Request, err error)

// Chain applies mws so that mws[0] is the outermost (runs first).
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// RequestIDHeader is the header used to receive and echo the request ID.
const RequestIDHeader = "X-Request-Id"

// maxIncomingRequestIDLen bounds a client-supplied X-Request-Id.
const maxIncomingRequestIDLen = 128

// RequestID puts a request ID on the request context (see
// logger.RequestID) and echoes it in the X-Request-Id response header.
// The ID is the API Gateway request ID when running in Lambda, else a
// well-formed incoming X-Request-Id, else a new UUIDv7.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := lambdahttp.RequestID(r.Context())
			if id == "" {
				id = sanitizeRequestID(r.Header.Get(RequestIDHeader))
			}
			if id == "" {
				id = newID()
			}
			w.Header().Set(RequestIDHeader, id)
			next.ServeHTTP(w, r.WithContext(logger.WithRequestID(r.Context(), id)))
		})
	}
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

// sanitizeRequestID accepts only short IDs made of URL-safe characters so a
// client cannot inject arbitrary data into logs and headers.
func sanitizeRequestID(s string) string {
	if s == "" || len(s) > maxIncomingRequestIDLen {
		return ""
	}
	for _, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == ':'
		if !ok {
			return ""
		}
	}
	return s
}

// Recover turns a panic in next into a call to writeErr (after logging the
// panic value and stack). http.ErrAbortHandler is re-panicked, as net/http
// expects.
func Recover(log *slog.Logger, writeErr ErrorWriter) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler { //nolint:errorlint // sentinel comparison is what net/http does
					panic(v)
				}
				log.ErrorContext(r.Context(), "panic recovered",
					slog.Any("panic", v),
					slog.String("stack", string(debug.Stack())),
				)
				writeErr(w, r, fmt.Errorf("panic: %v", v))
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// AccessLog logs one line per request after it completes.
func AccessLog(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(sw, r)
			status := sw.status
			if status == 0 {
				status = http.StatusOK
			}
			level := slog.LevelInfo
			if status >= http.StatusInternalServerError {
				level = slog.LevelError
			}
			log.LogAttrs(r.Context(), level, "http request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int64("bytes", sw.bytes),
				slog.Duration("duration", time.Since(start)),
				slog.String("remote_addr", r.RemoteAddr),
				slog.String("user_agent", r.UserAgent()),
			)
		})
	}
}

// statusWriter records the status code and body size.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// BodyLimit caps the request body at maxBytes using http.MaxBytesReader.
// Reading past the limit fails with *http.MaxBytesError, which
// internal/apperr maps to 413.
func BodyLimit(maxBytes int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}
