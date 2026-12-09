package service

import "errors"

// GadgetRepository is a repository interface: its methods are contracts
// (Create is not reported although nothing calls it).
type GadgetRepository interface {
	Create(g Gadget) error
	Get(id int) (Gadget, error)
}

// Gadget is the entity.
type Gadget struct {
	ID   int
	Name string
	// Note is read by reflection: fields with a tag are not checked.
	Note string `json:"note"`
}

// GadgetInput was used by Create and Update, both removed: only the test
// and its own methods refer to it.
type GadgetInput struct{ Name string }

func (in GadgetInput) validate() error {
	if in.Name == "" {
		return errors.New("name")
	}
	return nil
}

func (in GadgetInput) gadget(id int) Gadget { return Gadget{ID: id, Name: in.Name} }

// GadgetService lost Create: newID is still set but never read, and
// cache is assigned but never read.
type GadgetService struct {
	repo  GadgetRepository
	newID func() int
	cache Gadget
	hits  int
	stats struct{ n int }
	tx    TxRunner
}

// NewGadgetService is called by the handler.
func NewGadgetService(repo GadgetRepository, newID func() int, tx TxRunner) *GadgetService {
	return &GadgetService{repo: repo, newID: newID, tx: tx}
}

// Get is called by the handler.
func (s *GadgetService) Get(id int) (Gadget, error) {
	var g Gadget
	err := s.tx.Run(func() error {
		var err error
		g, err = s.repo.Get(id)
		return err
	})
	s.cache = g
	s.hits += 1
	s.stats.n = 1
	return g, err
}

// normalize is called only by the test.
func normalize(s string) string { return s }

// gadgetError satisfies error: Error is not reported.
type gadgetError struct{ msg string }

func (e gadgetError) Error() string { return e.msg }

// ErrGadget keeps gadgetError used.
var ErrGadget error = gadgetError{msg: "gadget"}

// Spy is used only by servicetest, which counts as a test.
type Spy struct{ Calls int }

// Page is generic; the handler reads its field Items.
type Page[T any] struct{ Items []T }

// ListGadgets is used by the handler.
func ListGadgets() Page[Gadget] { return Page[Gadget]{} }
