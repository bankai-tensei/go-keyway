// Package domain mirrors the real internal/domain (job.go and job_<name>.go).
package domain

import (
	"time"

	"github.com/google/uuid"
)

type JobPayload interface{ JobName() string }

// IndexNoteJob is the correct shape (internal/domain/job_index_note.go).
type IndexNoteJob struct {
	NoteID uuid.UUID `json:"note_id"`
}

func (IndexNoteJob) JobName() string { return "index_note" }

// A job without arguments is fine.
type RebuildJob struct{}

func (RebuildJob) JobName() string { return "rebuild" }

// SendMailJob copies data into the payload.
type SendMailJob struct {
	NoteID  uuid.UUID  `json:"note_id"`
	Title   string     `json:"title"`    // want `^jobpayload: field Title of job payload SendMailJob has type string; payloads carry IDs only \(uuid.UUID\): the handler reloads the current state by ID, since a job may run late or twice \(docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」\)$`
	SentAt  time.Time  `json:"sent_at"`  // want `jobpayload: field SentAt of job payload SendMailJob has type time.Time`
	OwnerID *uuid.UUID `json:"owner_id"` // want `jobpayload: field OwnerID of job payload SendMailJob has type \*uuid.UUID`
}

func (SendMailJob) JobName() string { return "send_mail" }

// TagJob has missing and non-snake_case tags, and an unexported field.
type TagJob struct {
	NoteID uuid.UUID // want `^jobpayload: field NoteID of job payload TagJob needs a snake_case JSON tag, e.g. .json:"note_id".: the tag is the wire name, so renaming the Go field must not change it \(docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」\)$`
	TagID  uuid.UUID `json:"tagId"`      // want `jobpayload: field TagID of job payload TagJob needs a snake_case JSON tag`
	UserID uuid.UUID `json:",omitempty"` // want `jobpayload: field UserID of job payload TagJob needs a snake_case JSON tag`
	ListID uuid.UUID `json:"list_id,omitempty"`
	other  uuid.UUID // want `jobpayload: field other of job payload TagJob is unexported`
}

func (TagJob) JobName() string { return "tag" }

// Embedding is not a list of IDs.
type Base struct{ ID uuid.UUID }

type EmbedJob struct {
	Base // want `jobpayload: job payload EmbedJob embeds Base`
}

func (EmbedJob) JobName() string { return "embed" }

// A non-struct payload.
type PingJob string // want `jobpayload: job payload PingJob must be a struct of uuid.UUID fields`

func (PingJob) JobName() string { return "ping" }

// A pointer receiver: *PtrJob implements JobPayload, PtrJob does not.
type PtrJob struct { // want `jobpayload: PtrJob implements domain.JobPayload only through a pointer receiver; declare func \(PtrJob\) JobName\(\) string with a value receiver`
	NoteID uuid.UUID `json:"note_id"`
}

func (*PtrJob) JobName() string { return "ptr" }

// Entities are not payloads.
type Note struct {
	ID    uuid.UUID
	Title string
}
