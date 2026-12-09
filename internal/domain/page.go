package domain

import (
	"encoding/base64"
	"fmt"

	"github.com/google/uuid"
)

// Paging limits. The service layer clamps ListParams.Limit into
// [1, MaxLimit] (DefaultLimit when the client sent none) before calling a
// repository; repositories may assume it is in range.
const (
	DefaultLimit = 20
	MaxLimit     = 100
)

// ListParams selects one page of a list ordered by ID descending
// (IDs are UUIDv7, so newest first).
type ListParams struct {
	// Cursor is a Page.NextCursor from an earlier call, or "" for the
	// first page. Decode it with After, not by hand.
	Cursor string
	// Limit is the page size, 1 <= Limit <= MaxLimit.
	Limit int
}

// After decodes p.Cursor. ok is false when there is no cursor (first
// page); otherwise id is the ID of the last item of the previous page and
// the next page holds the items whose ID is strictly less than id, whether
// or not the item id itself still exists. An undecodable cursor returns an
// error matching ErrInvalidCursor.
func (p ListParams) After() (id uuid.UUID, ok bool, err error) {
	if p.Cursor == "" {
		return uuid.Nil, false, nil
	}
	id, err = DecodeCursor(p.Cursor)
	if err != nil {
		return uuid.Nil, false, err
	}
	return id, true, nil
}

// Page is one page of a list.
type Page[T any] struct {
	// Items is never nil; an empty page has a zero-length slice.
	Items []T
	// NextCursor is non-empty exactly when more items follow this page.
	NextCursor string
}

// NewPage builds a Page from up to limit+1 items fetched in list order
// (ID descending): fetch one more item than asked for, and NewPage keeps
// the first limit items and sets NextCursor only if the extra item exists.
// This is how a full last page gets an empty NextCursor.
func NewPage[T any](fetched []T, limit int, id func(T) uuid.UUID) Page[T] {
	if len(fetched) <= limit {
		items := make([]T, len(fetched))
		copy(items, fetched)
		return Page[T]{Items: items}
	}
	items := make([]T, limit)
	copy(items, fetched[:limit])
	return Page[T]{Items: items, NextCursor: EncodeCursor(id(items[limit-1]))}
}

// cursorEncoding is unpadded URL-safe base64 that rejects non-canonical
// input, so every ID has exactly one cursor string.
var cursorEncoding = base64.RawURLEncoding.Strict()

const cursorLen = 22 // base64 length of 16 bytes without padding

// EncodeCursor returns the opaque, URL-safe cursor that resumes a list
// after the item with the given ID.
func EncodeCursor(id uuid.UUID) string {
	return cursorEncoding.EncodeToString(id[:])
}

// DecodeCursor is the inverse of EncodeCursor. Any other input, including
// "", returns an error matching ErrInvalidCursor. An empty cursor means
// "first page" and is not a cursor at all: use ListParams.After, which
// handles it, instead of calling DecodeCursor directly.
func DecodeCursor(s string) (uuid.UUID, error) {
	if len(s) != cursorLen {
		return uuid.Nil, fmt.Errorf("%w: malformed", ErrInvalidCursor)
	}
	var id uuid.UUID
	n, err := cursorEncoding.Decode(id[:], []byte(s))
	if err != nil || n != len(id) {
		return uuid.Nil, fmt.Errorf("%w: malformed", ErrInvalidCursor)
	}
	return id, nil
}
