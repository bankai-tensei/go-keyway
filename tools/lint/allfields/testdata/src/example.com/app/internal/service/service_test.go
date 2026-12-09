package service

import "example.com/app/internal/domain"

// Test files are not checked.
func partial() domain.Book { return domain.Book{ID: "x"} }
