package service

import "testing"

func TestGadget(t *testing.T) {
	in := GadgetInput{Name: "x"}
	if in.validate() != nil {
		t.Fatal()
	}
	_ = in.gadget(1)
	_ = normalize("x")
	s := NewGadgetService(nil, nil, NoTx{})
	_ = s.newID
	_ = s.cache
	NoTx{}.Close()
	(&WidgetService{}).helper()
}
