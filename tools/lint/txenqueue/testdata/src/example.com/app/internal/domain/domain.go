// Package domain mirrors the real internal/domain (same import path, so
// the types have the identity the analyzer sees in the repository).
package domain

import "github.com/google/uuid"

type JobPayload interface{ JobName() string }

type Note struct {
	ID    uuid.UUID
	Title string
}

type IndexNoteJob struct {
	NoteID uuid.UUID `json:"note_id"`
}

func (IndexNoteJob) JobName() string { return "index_note" }
