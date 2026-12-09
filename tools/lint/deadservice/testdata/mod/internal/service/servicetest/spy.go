// Package servicetest holds test doubles: it counts as tests.
package servicetest

import "example.com/app/internal/service"

// NewSpy uses service.Spy.
func NewSpy() *service.Spy { return &service.Spy{Calls: 1} }
