package domain

import (
	"time"

	"github.com/google/uuid"
)

// Bookmark is the bookmark resource.
type Bookmark struct {
	ID        uuid.UUID
	URL       string
	Title     string
	Archived  bool
	ReadAt    *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}
