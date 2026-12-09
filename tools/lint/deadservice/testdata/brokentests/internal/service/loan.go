// Package service has a test that no longer compiles.
package service

// LoanService is a resource service.
type LoanService struct{}

// Create is called by nothing that compiles.
func (s *LoanService) Create() {}
