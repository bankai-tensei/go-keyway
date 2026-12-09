// Package domain holds entities and domain errors shared by every layer.
//
// It may import only the standard library and github.com/google/uuid
// (enforced by depguard). HTTP status codes are NOT decided here: the
// mapping from these errors to responses lives in internal/apperr.
package domain

import (
	"errors"
	"regexp"
	"strings"
)

// Sentinel errors. Compare with errors.Is; wrap with fmt.Errorf("...: %w", err)
// to add context. internal/apperr maps each one to an HTTP status.
var (
	// ErrNotFound means the requested entity does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict means the operation conflicts with the current state
	// (for example a unique constraint).
	ErrConflict = errors.New("conflict")
	// ErrInvalidArgument means the input is semantically invalid.
	// Use InvalidArgument to attach field-level detail.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrInvalidCursor means a pagination cursor could not be decoded.
	ErrInvalidCursor = errors.New("invalid cursor")
)

// ConflictError is ErrConflict with a reason the API client may see:
// errors.Is(err, ErrConflict) is true for it, and internal/apperr writes
// Code as the problem's "code" member and Detail as its "detail" (409).
// Declare each reason once, as a package-level variable of the service
// that detects it, and return it (wrapping with %w is fine; the wrapper's
// text never reaches the client):
//
//	// ErrNoCopyAvailable: every copy of the book is on loan.
//	var ErrNoCopyAvailable = domain.NewConflict("no_copy_available", "Every copy of this book is on loan.")
//
//	return domain.Loan{}, fmt.Errorf("lend book %s: %w", bookID, ErrNoCopyAvailable)
//
// Tests compare with errors.Is(err, service.ErrNoCopyAvailable).
type ConflictError struct {
	// Code is a stable snake_case token that client code compares.
	Code string
	// Detail is a sentence written for API clients, in API terms.
	Detail string
}

// NewConflict returns a conflict reason. Both arguments must be constants
// (keywaylint's conflictreason checks it), so that no internal error text,
// ID or value can reach the client through them. It panics if code is not
// snake_case: reasons are package-level variables, so a bad code fails
// every test of the package at initialization.
func NewConflict(code, detail string) *ConflictError {
	if !conflictCode.MatchString(code) || detail == "" {
		panic("domain.NewConflict(" + code + ", ...): code must be snake_case and detail non-empty")
	}
	return &ConflictError{Code: code, Detail: detail}
}

var conflictCode = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func (e *ConflictError) Error() string { return ErrConflict.Error() + ": " + e.Code }

// Is makes errors.Is(err, ErrConflict) true.
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// FieldError describes one invalid input field.
type FieldError struct {
	// Field names the input as the client sent it: a JSON pointer for a
	// request-body field ("/read_at", the form the request validator
	// reports) and the bare name for a query or path parameter ("limit").
	Field string
	// Message is a short, client-safe explanation.
	Message string
}

// InvalidArgumentError carries field-level detail for ErrInvalidArgument.
// errors.Is(err, ErrInvalidArgument) is true for it.
type InvalidArgumentError struct {
	Fields []FieldError
}

// InvalidArgument returns an error that matches ErrInvalidArgument and
// carries the given field errors.
func InvalidArgument(fields ...FieldError) error {
	return &InvalidArgumentError{Fields: fields}
}

func (e *InvalidArgumentError) Error() string {
	if len(e.Fields) == 0 {
		return ErrInvalidArgument.Error()
	}
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Message)
	}
	return ErrInvalidArgument.Error() + ": " + strings.Join(parts, "; ")
}

// Is makes errors.Is(err, ErrInvalidArgument) true.
func (e *InvalidArgumentError) Is(target error) bool {
	return target == ErrInvalidArgument
}
