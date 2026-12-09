package service

import (
	"errors"
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// TestListParams: the List of every generated service normalizes the
// limit with listParams before calling its repository.
func TestListParams(t *testing.T) {
	for limit, want := range map[int]int{0: domain.DefaultLimit, 1: 1, domain.MaxLimit: domain.MaxLimit} {
		got, err := listParams(domain.ListParams{Limit: limit, Cursor: "c"})
		if err != nil || got.Limit != want || got.Cursor != "c" {
			t.Errorf("listParams(Limit %d) = %+v, %v; want Limit %d and the cursor kept", limit, got, err, want)
		}
	}
	for _, limit := range []int{-1, domain.MaxLimit + 1} {
		_, err := listParams(domain.ListParams{Limit: limit})
		ia, ok := errors.AsType[*domain.InvalidArgumentError](err)
		if !ok || len(ia.Fields) != 1 || ia.Fields[0].Field != "limit" {
			t.Errorf("listParams(Limit %d) = %v; want domain.InvalidArgument for limit", limit, err)
		}
	}
}
