package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

func TestNewConflict(t *testing.T) {
	reason := domain.NewConflict("already_returned", "The loan has already been returned.")
	if !errors.Is(reason, domain.ErrConflict) {
		t.Fatal("a conflict reason must match ErrConflict")
	}
	other := domain.NewConflict("no_copy_available", "Every copy is on loan.")
	if errors.Is(reason, other) {
		t.Fatal("two reasons must not match each other")
	}
	if got := reason.Error(); got != "conflict: already_returned" {
		t.Fatalf("Error() = %q", got)
	}
	for name, bad := range map[string]func(){
		"not snake_case": func() { _ = domain.NewConflict("Already-Returned", "x") },
		"empty code":     func() { _ = domain.NewConflict("", "x") },
		"empty detail":   func() { _ = domain.NewConflict("ok_code", "") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("NewConflict: %s did not panic", name)
				}
			}()
			bad()
		}()
	}
}

func TestInvalidArgument(t *testing.T) {
	err := fmt.Errorf("create note: %w", domain.InvalidArgument(domain.FieldError{Field: "title", Message: "must not be empty"}))
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatal("errors.Is(err, ErrInvalidArgument) = false")
	}
	var iae *domain.InvalidArgumentError
	if !errors.As(err, &iae) || len(iae.Fields) != 1 || iae.Fields[0].Field != "title" {
		t.Fatalf("errors.As: got %+v", iae)
	}
	if got, want := err.Error(), "create note: invalid argument: title: must not be empty"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
