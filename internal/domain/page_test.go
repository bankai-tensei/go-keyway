package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, id := range []uuid.UUID{uuid.Nil, uuid.Max, uuid.Must(uuid.NewV7())} {
		c := domain.EncodeCursor(id)
		if strings.ContainsAny(c, "+/=") {
			t.Errorf("EncodeCursor(%s) = %q: not URL-safe", id, c)
		}
		got, err := domain.DecodeCursor(c)
		if err != nil || got != id {
			t.Errorf("DecodeCursor(EncodeCursor(%s)) = %s, %v", id, got, err)
		}
	}
}

func TestDecodeCursorInvalid(t *testing.T) {
	valid := domain.EncodeCursor(uuid.Max) // "_____________________w"
	for _, s := range []string{
		"",
		"x",
		"not a cursor at all!!!",
		valid + "A",
		valid[:21],
		valid[:21] + "_", // non-zero trailing bits: non-canonical
		valid[:21] + "=",
		uuid.Max.String(),
	} {
		if _, err := domain.DecodeCursor(s); !errors.Is(err, domain.ErrInvalidCursor) {
			t.Errorf("DecodeCursor(%q) error = %v, want ErrInvalidCursor", s, err)
		}
	}
}

func TestListParamsAfter(t *testing.T) {
	if _, ok, err := (domain.ListParams{}).After(); ok || err != nil {
		t.Errorf("empty cursor: ok=%v err=%v, want false, nil", ok, err)
	}
	id := uuid.Must(uuid.NewV7())
	got, ok, err := domain.ListParams{Cursor: domain.EncodeCursor(id)}.After()
	if !ok || err != nil || got != id {
		t.Errorf("valid cursor: %s %v %v", got, ok, err)
	}
	if _, ok, err := (domain.ListParams{Cursor: "??"}).After(); ok || !errors.Is(err, domain.ErrInvalidCursor) {
		t.Errorf("invalid cursor: ok=%v err=%v", ok, err)
	}
}

func TestNewPage(t *testing.T) {
	ids := []uuid.UUID{{3}, {2}, {1}}
	self := func(id uuid.UUID) uuid.UUID { return id }

	p := domain.NewPage(ids[:0], 2, self)
	if p.Items == nil || len(p.Items) != 0 || p.NextCursor != "" {
		t.Errorf("empty: %+v", p)
	}
	p = domain.NewPage(ids[:2], 2, self) // exactly limit: last page
	if len(p.Items) != 2 || p.NextCursor != "" {
		t.Errorf("exactly limit: %+v", p)
	}
	p = domain.NewPage(ids, 2, self) // limit+1: more follow
	if len(p.Items) != 2 || p.NextCursor != domain.EncodeCursor(ids[1]) {
		t.Errorf("limit+1: %+v", p)
	}
}

func TestNormalizeTime(t *testing.T) {
	in := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.FixedZone("JST", 9*3600))
	got := domain.NormalizeTime(in)
	want := time.Date(2026, 1, 1, 18, 4, 5, 123456000, time.UTC)
	if !got.Equal(want) || !domain.IsNormalizedTime(got) {
		t.Errorf("NormalizeTime = %v, want %v", got, want)
	}
	if domain.IsNormalizedTime(in) || domain.IsNormalizedTime(in.UTC()) {
		t.Error("IsNormalizedTime accepted a non-UTC or sub-microsecond time")
	}
	if domain.NormalizeTimePtr(nil) != nil || !domain.NormalizeTimePtr(&in).Equal(want) {
		t.Error("NormalizeTimePtr")
	}
}
