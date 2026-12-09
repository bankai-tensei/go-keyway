package domain

import "regexp"

// JobPayload is the payload of an asynchronous job (an SQS message in
// production). Each job has one payload type, in internal/domain/job_<name>.go,
// and the type names its job:
//
//	type IndexNoteJob struct {
//		NoteID uuid.UUID `json:"note_id"`
//	}
//
//	func (IndexNoteJob) JobName() string { return "index_note" }
//
// Rules:
//   - JobName has a VALUE receiver and returns a constant, so the job
//     registry can ask a zero value for the name.
//   - The name matches JobNamePattern (snake_case). The queue of a job is
//     named after it, in infra/ and by the enqueuer.
//   - A payload carries IDs, not data: the handler reloads what it needs, so
//     a job delivered late or twice sees the current state.
//   - The payload is encoded as JSON. Evolve it by adding fields only: a
//     message queued before a deploy must still decode after it, and the
//     other way round.
type JobPayload interface {
	JobName() string
}

// JobNamePattern is what a job or cron name must match: snake_case,
// starting with a letter.
var JobNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// MaxJobNameLen bounds job and cron names so the physical names derived
// from them stay valid: SQS queues (80 characters,
// "go-keyway-<stage>-job-<name>-dlq") and EventBridge schedules (64,
// "go-keyway-<stage>-cron-<name>"), with stages of up to 16 characters.
const MaxJobNameLen = 32

// ValidJobName reports whether name can be used as a job or cron name.
func ValidJobName(name string) bool {
	return len(name) <= MaxJobNameLen && JobNamePattern.MatchString(name)
}
