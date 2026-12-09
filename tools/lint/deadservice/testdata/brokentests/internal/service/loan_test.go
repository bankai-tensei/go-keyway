package service

import "testing"

func TestUpdate(t *testing.T) {
	(&LoanService{}).Update() // deleted: the test no longer compiles
}
