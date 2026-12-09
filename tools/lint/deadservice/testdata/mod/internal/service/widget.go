package service

// WidgetService is a resource service.
type WidgetService struct {
	Base
	n int
}

// Get is called by the handler.
func (s *WidgetService) Get() int { return s.n + s.ID }

// Create is called only by the test (its operation was removed).
func (s *WidgetService) Create() int { return s.Create2() }

// Create2 is called only by Create, itself dead: reported once Create is
// deleted (not before).
func (s *WidgetService) Create2() int { return 1 }

// Recount calls itself only.
func (s *WidgetService) Recount(n int) int {
	if n == 0 {
		return 0
	}
	return s.Recount(n - 1)
}

// Lend is used as a method value by a job handler.
func (s *WidgetService) Lend() error { return nil }

// helper is unexported and called only by the test.
func (s *WidgetService) helper() {}

// Base is embedded; its field ID is read through the promotion s.ID.
type Base struct{ ID int }

// TxRunner is satisfied structurally by NoTx.
type TxRunner interface{ Run(fn func() error) error }

// NoTx is not a <R>Service; the handler uses it.
type NoTx struct{}

// Run is never called directly but satisfies TxRunner: not reported.
func (NoTx) Run(fn func() error) error { return fn() }

// Close matches no interface and only the test calls it.
func (NoTx) Close() {}

// Archive is called by nothing at all, not even a test.
func (s *WidgetService) Archive() {}

// Rebuild is called only by a contract-tagged test.
func (s *WidgetService) Rebuild() {}

// orphan is called by nothing at all.
func orphan() {}
