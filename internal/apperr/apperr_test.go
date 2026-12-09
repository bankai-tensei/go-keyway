package apperr_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/bankai-tensei/go-keyway/internal/apperr"
	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

type result struct {
	status  int
	problem api.Problem
	logs    string
}

func do(t *testing.T, call func(p *apperr.Responder, w http.ResponseWriter, r *http.Request)) result {
	t.Helper()
	var logBuf bytes.Buffer
	p := apperr.NewResponder(logger.New(&logBuf, slog.LevelDebug))
	req := httptest.NewRequest(http.MethodGet, "/things/1", nil)
	req = req.WithContext(logger.WithRequestID(req.Context(), "req-1"))
	rec := httptest.NewRecorder()
	call(p, rec, req)

	if ct := rec.Header().Get("Content-Type"); ct != apperr.ContentType {
		t.Fatalf("Content-Type = %q", ct)
	}
	var pr api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	if pr.RequestID != "req-1" || pr.Status != rec.Code || pr.Type != "about:blank" || pr.Title != http.StatusText(rec.Code) {
		t.Fatalf("problem = %+v (status %d)", pr, rec.Code)
	}
	if pr.Instance == nil || *pr.Instance != "/things/1" {
		t.Fatalf("instance = %v", pr.Instance)
	}
	return result{status: rec.Code, problem: pr, logs: logBuf.String()}
}

func TestWriteMapsDomainErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantFields []api.FieldError
	}{
		{"not found", fmt.Errorf("get note: %w", domain.ErrNotFound), 404, nil},
		{"conflict", fmt.Errorf("create: %w", domain.ErrConflict), 409, nil},
		{"invalid argument sentinel", domain.ErrInvalidArgument, 400, nil},
		{"invalid argument with fields", fmt.Errorf("x: %w", domain.InvalidArgument(domain.FieldError{Field: "title", Message: "required"})), 400,
			[]api.FieldError{{Field: "title", Message: "required"}}},
		{"invalid cursor", fmt.Errorf("list: %w", domain.ErrInvalidCursor), 400, []api.FieldError{{Field: "cursor", Message: "invalid cursor"}}},
		{"body too large", fmt.Errorf("read: %w", &http.MaxBytesError{Limit: 10}), 413, nil},
		{"unknown error", errors.New("pq: password authentication failed for user secret"), 500, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) { p.Write(w, r, tt.err) })
			if res.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", res.status, tt.wantStatus)
			}
			var got []api.FieldError
			if res.problem.Errors != nil {
				got = *res.problem.Errors
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.wantFields) {
				t.Errorf("errors = %v, want %v", got, tt.wantFields)
			}
		})
	}
}

// errNoCopy is declared the way a service declares a conflict reason.
var errNoCopy = domain.NewConflict("no_copy_available", "Every copy of this book is on loan.")

// A conflict reason reaches the client as code and detail; the wrapping
// text (IDs, internal context) does not. A plain ErrConflict (e.g. a
// unique violation) keeps the fixed detail and has no code.
func TestConflictReason(t *testing.T) {
	err := fmt.Errorf("lend book 0190-secret-id: tx: %w", errNoCopy)
	if !errors.Is(err, domain.ErrConflict) || !errors.Is(err, errNoCopy) {
		t.Fatalf("errors.Is: ErrConflict %v, the reason %v; want both true", errors.Is(err, domain.ErrConflict), errors.Is(err, errNoCopy))
	}
	res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) { p.Write(w, r, err) })
	if res.status != http.StatusConflict {
		t.Fatalf("status = %d, want 409", res.status)
	}
	if res.problem.Code == nil || *res.problem.Code != "no_copy_available" {
		t.Errorf("code = %v, want no_copy_available", res.problem.Code)
	}
	if res.problem.Detail == nil || *res.problem.Detail != "Every copy of this book is on loan." {
		t.Errorf("detail = %v, want the reason's detail", res.problem.Detail)
	}
	if strings.Contains(*res.problem.Detail, "secret") || res.problem.Errors != nil {
		t.Errorf("problem leaks the wrapped error: %+v", res.problem)
	}
	if !strings.Contains(res.logs, "0190-secret-id") {
		t.Errorf("the full error is not logged: %s", res.logs)
	}

	plain := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
		p.Write(w, r, fmt.Errorf("create: %w", domain.ErrConflict))
	})
	if plain.status != http.StatusConflict || plain.problem.Code != nil ||
		plain.problem.Detail == nil || *plain.problem.Detail != "The request conflicts with the current state of the resource." {
		t.Errorf("plain conflict: status %d, code %v, detail %v", plain.status, plain.problem.Code, plain.problem.Detail)
	}
}

func TestUnknownErrorIsNotLeakedButLogged(t *testing.T) {
	secret := "pq: password authentication failed for user secret"
	res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) { p.Write(w, r, errors.New(secret)) })
	if res.status != 500 {
		t.Fatalf("status = %d", res.status)
	}
	if strings.Contains(*res.problem.Detail, "secret") {
		t.Fatalf("detail leaks the error: %q", *res.problem.Detail)
	}
	if !strings.Contains(res.logs, secret) || !strings.Contains(res.logs, `"request_id":"req-1"`) || !strings.Contains(res.logs, `"level":"ERROR"`) {
		t.Fatalf("logs = %s", res.logs)
	}
}

func TestHookAdapters(t *testing.T) {
	t.Run("param binding error is 400", func(t *testing.T) {
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
			p.ParamError(w, r, errors.New("invalid format for parameter id"))
		})
		if res.status != 400 {
			t.Fatalf("status = %d", res.status)
		}
	})
	t.Run("generated param binding error names the parameter", func(t *testing.T) {
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
			p.ParamError(w, r, &api.InvalidParamFormatError{ParamName: "id", Err: errors.New("invalid UUID length: 3")})
		})
		if res.status != 400 || res.problem.Errors == nil || (*res.problem.Errors)[0].Field != "id" {
			t.Fatalf("status = %d, errors = %v", res.status, res.problem.Errors)
		}
	})
	t.Run("param binding error text stays in the log", func(t *testing.T) {
		// What oapi-codegen's binding returns for GET /notes/not-a-uuid.
		bindErr := &api.InvalidParamFormatError{ParamName: "id", Err: errors.New("error unmarshaling 'not-a-uuid' text as *uuid.UUID: invalid UUID length: 10")}
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) { p.ParamError(w, r, bindErr) })
		body, _ := json.Marshal(res.problem)
		for _, s := range []string{"uuid.", "*", "unmarshaling", "invalid UUID length"} {
			if strings.Contains(string(body), s) {
				t.Errorf("body contains %q: %s", s, body)
			}
		}
		if res.problem.Detail == nil || *res.problem.Detail != `Parameter "id" is invalid.` {
			t.Errorf("detail = %v", res.problem.Detail)
		}
		if !strings.Contains(res.logs, "*uuid.UUID") {
			t.Errorf("the original error is not logged: %s", res.logs)
		}
	})
	t.Run("body decode error text stays in the log", func(t *testing.T) {
		decodeErr := errors.New("can't decode JSON body: json: cannot unmarshal number into Go struct field NoteInput.title of type string")
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) { p.RequestError(w, r, decodeErr) })
		if res.status != 400 || res.problem.Detail == nil || strings.Contains(*res.problem.Detail, "Go struct") {
			t.Errorf("status = %d, detail = %v", res.status, res.problem.Detail)
		}
		if !strings.Contains(res.logs, "Go struct field") {
			t.Errorf("the original error is not logged: %s", res.logs)
		}
	})
	t.Run("body decode error is 400", func(t *testing.T) {
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
			p.RequestError(w, r, errors.New("can't decode JSON body: unexpected EOF"))
		})
		if res.status != 400 {
			t.Fatalf("status = %d", res.status)
		}
	})
	t.Run("body decode error caused by size limit is 413", func(t *testing.T) {
		res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
			p.RequestError(w, r, fmt.Errorf("can't decode JSON body: %w", &http.MaxBytesError{Limit: 1}))
		})
		if res.status != 413 {
			t.Fatalf("status = %d", res.status)
		}
	})

	validation := []struct {
		name       string
		err        error
		optStatus  int
		wantStatus int
		wantField  string
	}{
		{"path not found", routers.ErrPathNotFound, 404, 404, ""},
		{"method not allowed reported as 404 by the middleware", routers.ErrMethodNotAllowed, 404, 405, ""},
		{"query parameter violation", &openapi3filter.RequestError{
			Parameter: &openapi3.Parameter{Name: "limit", In: "query"},
			Err:       &openapi3.SchemaError{Reason: "number must be at most 100"},
		}, 400, 400, "limit"},
		{"unsupported body property", &openapi3filter.RequestError{
			RequestBody: &openapi3.RequestBody{},
			Err:         &openapi3.SchemaError{SchemaField: "properties", Reason: `property "id" is unsupported`},
		}, 400, 400, "/id"},
		{"body too large while validating", &openapi3filter.RequestError{
			RequestBody: &openapi3.RequestBody{},
			Err:         &http.MaxBytesError{Limit: 1},
		}, 400, 413, ""},
		{"unexpected validator failure", errors.New("error validating route: boom"), 500, 500, ""},
	}
	for _, tt := range validation {
		t.Run("validator: "+tt.name, func(t *testing.T) {
			res := do(t, func(p *apperr.Responder, w http.ResponseWriter, r *http.Request) {
				p.ValidationError(context.Background(), tt.err, w, r, nethttpmiddleware.ErrorHandlerOpts{StatusCode: tt.optStatus})
			})
			if res.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", res.status, tt.wantStatus)
			}
			if tt.wantField != "" {
				if res.problem.Errors == nil || (*res.problem.Errors)[0].Field != tt.wantField {
					t.Fatalf("errors = %v", res.problem.Errors)
				}
			}
		})
	}
}
