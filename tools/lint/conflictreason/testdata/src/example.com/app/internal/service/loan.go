package service

import (
	"fmt"

	"example.com/app/internal/domain"
)

const alreadyReturned = "The loan has already been returned."

// Constants: fine.
var (
	ErrNoCopyAvailable = domain.NewConflict("no_copy_available", "Every copy of this book is on loan.")
	ErrAlreadyReturned = domain.NewConflict("already_returned", alreadyReturned)
)

func lend(id string, err error) error {
	if err != nil {
		return domain.NewConflict("lend_failed", err.Error()) // want `conflictreason: the detail of domain.NewConflict must be a constant`
	}
	code := "x"
	_ = domain.NewConflict(code, fmt.Sprintf("book %s", id)) // want `the code of domain.NewConflict must be a constant` `the detail of domain.NewConflict must be a constant`
	return fmt.Errorf("lend book %s: %w", id, ErrNoCopyAvailable)
}
