package dynamo

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

func TestMapErr(t *testing.T) {
	id := uuid.New()
	if mapErr("get", id, nil) != nil {
		t.Error("mapErr(nil) != nil")
	}
	for _, c := range []struct {
		in, want error
	}{
		{ddb.ErrItemExists, domain.ErrConflict},
		{ddb.ErrItemNotFound, domain.ErrNotFound},
		{&ddb.TxConditionError{Err: ddb.ErrItemNotFound}, domain.ErrNotFound},
	} {
		got := mapErr("op", id, c.in)
		if !errors.Is(got, c.want) || !errors.Is(got, c.in) {
			t.Errorf("mapErr(%v) = %v, want it to match %v and keep the cause", c.in, got, c.want)
		}
	}
	other := errors.New("throttled")
	if got := mapErr("op", id, other); !errors.Is(got, other) || errors.Is(got, domain.ErrNotFound) || errors.Is(got, domain.ErrConflict) {
		t.Errorf("mapErr(other) = %v", got)
	}
}

type item struct{ id uuid.UUID }

func TestList(t *testing.T) {
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	var gotAfter *uuid.UUID
	var gotLimit int
	query := func(_ context.Context, after *uuid.UUID, limit int) ([]item, error) {
		gotAfter, gotLimit = after, limit
		out := make([]item, 0, len(ids))
		for _, id := range ids[:min(limit, len(ids))] {
			out = append(out, item{id})
		}
		return out, nil
	}
	conv := func(i item) uuid.UUID { return i.id }
	id := func(u uuid.UUID) uuid.UUID { return u }

	page, err := list(t.Context(), "list", domain.ListParams{Limit: 2}, query, conv, id)
	if err != nil {
		t.Fatal(err)
	}
	if gotAfter != nil || gotLimit != 3 {
		t.Errorf("query(after=%v, limit=%d), want (nil, Limit+1=3)", gotAfter, gotLimit)
	}
	if len(page.Items) != 2 || page.NextCursor != domain.EncodeCursor(ids[1]) {
		t.Errorf("page = %+v", page)
	}

	if _, err := list(t.Context(), "list", domain.ListParams{Cursor: page.NextCursor, Limit: 5}, query, conv, id); err != nil {
		t.Fatal(err)
	}
	if gotAfter == nil || *gotAfter != ids[1] || gotLimit != 6 {
		t.Errorf("query(after=%v, limit=%d), want (%s, 6)", gotAfter, gotLimit, ids[1])
	}

	if _, err := list(t.Context(), "list", domain.ListParams{Cursor: "!", Limit: 1}, query, conv, id); !errors.Is(err, domain.ErrInvalidCursor) {
		t.Errorf("bad cursor: %v, want domain.ErrInvalidCursor", err)
	}

	empty, err := list(t.Context(), "list", domain.ListParams{Limit: 1}, func(context.Context, *uuid.UUID, int) ([]item, error) { return nil, nil }, conv, id)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextCursor != "" {
		t.Errorf("empty page = %+v, %v; want non-nil empty Items", empty, err)
	}

	boom := errors.New("boom")
	if _, err := list(t.Context(), "list", domain.ListParams{Limit: 1}, func(context.Context, *uuid.UUID, int) ([]item, error) { return nil, boom }, conv, id); !errors.Is(err, boom) {
		t.Errorf("query error: %v", err)
	}
}
