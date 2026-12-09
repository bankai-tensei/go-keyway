package handler

import "example.com/app/internal/service"

func Get(s *service.WidgetService) int { return s.Get() }

func Job(s *service.WidgetService) func() error { return s.Lend }

func Gadget(id int) (string, error) {
	s := service.NewGadgetService(nil, nil, service.NoTx{})
	g, err := s.Get(id)
	return g.Name + g.Note + string(rune(g.ID)) + string(rune(len(service.ListGadgets().Items))), err
}
