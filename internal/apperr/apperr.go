// Package apperr is the ONE place that turns an error into an HTTP
// response: an RFC 9457 application/problem+json body built from the
// generated api.Problem type.
//
// Every error path funnels here:
//   - handlers:                    return nil, err  (strict ResponseErrorHandlerFunc)
//   - request body decoding:       strict RequestErrorHandlerFunc
//   - path/query/header binding:   std-http ErrorHandlerFunc
//   - OpenAPI request validation:  nethttp-middleware ErrorHandlerWithOpts
//   - panics:                      httpmw.Recover(..., Responder.Write)
//
// Handlers never write error responses themselves and never pick status
// codes: they return domain errors (internal/domain) and the mapping below
// decides. Unknown errors become 500 with a generic detail and are logged
// with the request ID; their text never reaches the client. The only
// service-chosen text a client sees is a conflict reason
// (domain.NewConflict: constant code and detail) and field messages of
// domain.InvalidArgument.
package apperr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// ContentType is the media type of every error response.
const ContentType = "application/problem+json"

// Client-facing details. Never put err.Error() of an unknown error here.
const (
	detailInternal         = "An unexpected error occurred."
	detailNotFound         = "The requested resource was not found."
	detailConflict         = "The request conflicts with the current state of the resource."
	detailInvalidArgument  = "The request is invalid."
	detailInvalidCursor    = "The pagination cursor is invalid."
	detailTooLarge         = "The request body is too large."
	detailNoRoute          = "No operation matches the request path."
	detailMethodNotAllowed = "The method is not allowed for this path."
	detailSchema           = "The request does not match the API schema."
	detailInvalidParam     = "A request parameter is invalid."
	detailUndecodableBody  = "The request body could not be decoded."
)

// Responder writes problem+json responses. Build one in internal/app and
// pass its methods to the hooks listed in the package doc.
type Responder struct {
	log *slog.Logger
}

// NewResponder returns a Responder that logs unexpected errors to log.
func NewResponder(log *slog.Logger) *Responder {
	return &Responder{log: log}
}

// statusError is an error that already knows its HTTP status. Only the
// hook adapters in this package create it; handlers return domain errors.
type statusError struct {
	status int
	detail string
	fields []domain.FieldError
	err    error
}

func (e *statusError) Error() string {
	if e.err != nil {
		return e.err.Error()
	}
	return e.detail
}

func (e *statusError) Unwrap() error { return e.err }

// problem is the classified form of an error.
type problem struct {
	status int
	detail string
	code   string
	fields []domain.FieldError
}

// classify maps an error to a status and client-safe detail. This switch is
// the single source of truth for error → status mapping.
func classify(err error) problem {
	var (
		tooLarge *http.MaxBytesError
		invalid  *domain.InvalidArgumentError
		conflict *domain.ConflictError
		se       *statusError
	)
	switch {
	case errors.As(err, &tooLarge):
		return problem{status: http.StatusRequestEntityTooLarge, detail: detailTooLarge}
	case errors.As(err, &se):
		return problem{status: se.status, detail: se.detail, fields: se.fields}
	case errors.Is(err, domain.ErrNotFound):
		return problem{status: http.StatusNotFound, detail: detailNotFound}
	case errors.As(err, &conflict):
		// The service's reason (domain.NewConflict, constant text), never
		// err.Error(): wrappers may carry IDs and internal context.
		return problem{status: http.StatusConflict, detail: conflict.Detail, code: conflict.Code}
	case errors.Is(err, domain.ErrConflict):
		return problem{status: http.StatusConflict, detail: detailConflict}
	case errors.Is(err, domain.ErrInvalidCursor):
		return problem{status: http.StatusBadRequest, detail: detailInvalidCursor,
			fields: []domain.FieldError{{Field: "cursor", Message: "invalid cursor"}}}
	case errors.As(err, &invalid):
		return problem{status: http.StatusBadRequest, detail: detailInvalidArgument, fields: invalid.Fields}
	case errors.Is(err, domain.ErrInvalidArgument):
		return problem{status: http.StatusBadRequest, detail: detailInvalidArgument}
	default:
		return problem{status: http.StatusInternalServerError, detail: detailInternal}
	}
}

// Write converts err into a problem+json response. It is the strict-server
// ResponseErrorHandlerFunc and the httpmw.Recover error writer.
func (p *Responder) Write(w http.ResponseWriter, r *http.Request, err error) {
	pr := classify(err)
	ctx := r.Context()
	if pr.status >= http.StatusInternalServerError {
		p.log.ErrorContext(ctx, "request failed", slog.Int("status", pr.status), slog.Any("error", err))
	} else {
		p.log.DebugContext(ctx, "request rejected", slog.Int("status", pr.status), slog.Any("error", err))
	}
	writeProblem(w, r, pr)
}

func writeProblem(w http.ResponseWriter, r *http.Request, pr problem) {
	body := api.Problem{
		Type:      "about:blank",
		Title:     http.StatusText(pr.status),
		Status:    pr.status,
		RequestID: logger.RequestID(r.Context()),
	}
	if pr.detail != "" {
		body.Detail = &pr.detail
	}
	if pr.code != "" {
		body.Code = &pr.code
	}
	if path := r.URL.Path; path != "" {
		body.Instance = &path
	}
	if len(pr.fields) > 0 {
		fes := make([]api.FieldError, 0, len(pr.fields))
		for _, f := range pr.fields {
			fes = append(fes, api.FieldError{Field: f.Field, Message: f.Message})
		}
		body.Errors = &fes
	}
	h := w.Header()
	h.Set("Content-Type", ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Del("Content-Length")
	w.WriteHeader(pr.status)
	_ = json.NewEncoder(w).Encode(body) // the client is gone if this fails
}

// ParamError is the std-http ErrorHandlerFunc: a path, query or header
// parameter could not be bound to its Go type. The validator in front of
// the router normally rejects such values first; this is the fallback. The
// client sees the parameter name and what is wrong in API terms only: the
// binding error's text names Go types (e.g. "*uuid.UUID"), so it goes to the
// log line (via Write) and never into the response.
func (p *Responder) ParamError(w http.ResponseWriter, r *http.Request, err error) {
	fields := paramFields(err)
	detail := detailInvalidParam
	if len(fields) > 0 {
		detail = fmt.Sprintf("Parameter %q is invalid.", fields[0].Field)
	}
	p.Write(w, r, &statusError{status: http.StatusBadRequest, detail: detail, fields: fields, err: err})
}

// paramFields extracts the parameter name from the binding errors that
// oapi-codegen generates into internal/gen/api. The messages are fixed
// strings: the wrapped errors are Go-level and must not reach clients.
func paramFields(err error) []domain.FieldError {
	var (
		format   *api.InvalidParamFormatError
		required *api.RequiredParamError
		header   *api.RequiredHeaderError
		jsonErr  *api.UnmarshalingParamError
		tooMany  *api.TooManyValuesForParamError
		cookie   *api.UnescapedCookieParamError
	)
	var name, msg string
	switch {
	case errors.As(err, &format):
		name, msg = format.ParamName, "has an invalid format"
	case errors.As(err, &required):
		name, msg = required.ParamName, "is required"
	case errors.As(err, &header):
		name, msg = header.ParamName, "is required"
	case errors.As(err, &jsonErr):
		name, msg = jsonErr.ParamName, "is not valid JSON for its schema"
	case errors.As(err, &tooMany):
		name, msg = tooMany.ParamName, "expected one value"
	case errors.As(err, &cookie):
		name, msg = cookie.ParamName, "invalid escaping"
	default:
		return nil
	}
	return []domain.FieldError{{Field: name, Message: msg}}
}

// RequestError is the strict-server RequestErrorHandlerFunc: the request
// body could not be decoded.
func (p *Responder) RequestError(w http.ResponseWriter, r *http.Request, err error) {
	// err names Go types (encoding/json); it is logged, not returned.
	p.Write(w, r, &statusError{status: http.StatusBadRequest, detail: detailUndecodableBody, err: err})
}

// ValidationError is the nethttp-middleware ErrorHandlerWithOpts: the
// request did not match api/openapi.yaml (unknown path, wrong method,
// schema violation).
func (p *Responder) ValidationError(_ context.Context, err error, w http.ResponseWriter, r *http.Request, opts nethttpmiddleware.ErrorHandlerOpts) {
	p.Write(w, r, validationStatusError(err, opts.StatusCode))
}

func validationStatusError(err error, status int) error {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return err
	case errors.Is(err, routers.ErrMethodNotAllowed):
		// The middleware reports every routing failure as 404.
		return &statusError{status: http.StatusMethodNotAllowed, detail: detailMethodNotAllowed, err: err}
	case errors.Is(err, routers.ErrPathNotFound):
		return &statusError{status: http.StatusNotFound, detail: detailNoRoute, err: err}
	case status >= http.StatusBadRequest && status < http.StatusInternalServerError:
		return &statusError{status: status, detail: detailSchema, fields: schemaFields(err), err: err}
	default:
		return err // unexpected: 500, logged
	}
}

// schemaFields extracts field-level detail from kin-openapi errors.
func schemaFields(err error) []domain.FieldError {
	var errs []error
	var me openapi3.MultiError
	if errors.As(err, &me) {
		errs = me
	} else {
		errs = []error{err}
	}
	var out []domain.FieldError
	for _, e := range errs {
		var re *openapi3filter.RequestError
		if !errors.As(e, &re) {
			continue
		}
		var sch *openapi3.SchemaError
		hasSchema := errors.As(re.Err, &sch)
		switch {
		case re.Parameter != nil:
			msg := re.Reason
			if hasSchema {
				msg = sch.Reason
			} else if msg == "" {
				// A decoding failure (openapi3filter.ParseError); its text
				// carries Go error strings (strconv), so describe the
				// expected type instead.
				msg = "must be " + expectedType(re.Parameter.Schema)
			}
			out = append(out, domain.FieldError{Field: re.Parameter.Name, Message: msg})
		case hasSchema:
			out = append(out, domain.FieldError{Field: schemaPointer(sch), Message: sch.Reason})
		case re.RequestBody != nil:
			msg := re.Reason
			if msg == "" && re.Err != nil {
				msg = re.Err.Error()
			}
			out = append(out, domain.FieldError{Field: "body", Message: msg})
		}
	}
	return out
}

// expectedType describes a parameter's schema type for an error message,
// e.g. "an integer" or "a string (uuid)".
func expectedType(ref *openapi3.SchemaRef) string {
	if ref == nil || ref.Value == nil || ref.Value.Type == nil {
		return "a valid value"
	}
	sch := ref.Value
	var s string
	switch {
	case sch.Type.Is(openapi3.TypeInteger):
		s = "an integer"
	case sch.Type.Is(openapi3.TypeNumber):
		s = "a number"
	case sch.Type.Is(openapi3.TypeBoolean):
		s = "a boolean"
	case sch.Type.Is(openapi3.TypeString):
		s = "a string"
	case sch.Type.Is(openapi3.TypeArray):
		s = "an array"
	case sch.Type.Is(openapi3.TypeObject):
		s = "an object"
	default:
		return "a valid value"
	}
	if sch.Format != "" {
		s += " (" + sch.Format + ")"
	}
	return s
}

// schemaPointer returns the JSON pointer of the offending field. kin-openapi
// puts the key of a missing required property into the path, but not the
// key of a property rejected by additionalProperties: false, so that key
// is recovered from the reason.
func schemaPointer(sch *openapi3.SchemaError) string {
	path := sch.JSONPointer()
	var key string
	if sch.SchemaField == "properties" {
		if _, err := fmt.Sscanf(sch.Reason, "property %q is unsupported", &key); err == nil {
			path = append(path, key)
		}
	}
	return "/" + strings.Join(path, "/")
}
