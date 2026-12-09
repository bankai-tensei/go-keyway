//go:build contract

package service

import "testing"

func TestRebuild(t *testing.T) {
	(&WidgetService{}).Rebuild()
}
