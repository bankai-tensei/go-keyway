package domain

import (
	"time"

	"github.com/google/uuid"
)

// Note is the note resource.
type Note struct {
	ID          uuid.UUID
	Title       string
	Body        string
	PublishedAt *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}
