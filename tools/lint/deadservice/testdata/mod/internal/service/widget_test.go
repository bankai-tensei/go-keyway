package service

import "testing"

func TestCreate(t *testing.T) {
	s := &WidgetService{}
	_ = s.Create()
	_ = s.Recount(1)
}
