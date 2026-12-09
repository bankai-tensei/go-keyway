package domain

import "github.com/google/uuid"

// IndexNoteJob is the payload of the index_note job, handled by
// internal/handler/job/index_note.go. Carry IDs only, never data: the
// handler reloads the current state (see JobPayload). Add fields only, so
// queued messages keep decoding across deploys.
type IndexNoteJob struct {
	// NoteID is the note whose index row (table note_index) to recompute.
	NoteID uuid.UUID `json:"note_id"`
}

// JobName returns "index_note", the job's name (its queue is
// go-keyway-<stage>-job-index_note).
func (IndexNoteJob) JobName() string { return "index_note" }
