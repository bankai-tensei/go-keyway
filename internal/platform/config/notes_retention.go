package config

import "time"

// NOTES_RETENTION is the setting of the sample cron cleanup (docs/agents/jobs-cron.md):
// how long a note is kept after its creation; cleanup deletes older notes
// (and their note_index rows). A Go duration of at least MinNotesRetention,
// e.g. 720h for 30 days. 0, the default, keeps notes forever: cleanup then
// deletes nothing.

// MinNotesRetention is the shortest non-zero NOTES_RETENTION. It guards
// against a unit slip ("30m" meant as 30 days) deleting almost every note.
const MinNotesRetention = 24 * time.Hour

// maxNotesRetention keeps the cut-off computation far from overflow.
const maxNotesRetention = 100 * 365 * 24 * time.Hour

// notesRetention reads NOTES_RETENTION (Services.NotesRetention).
func (e *env) notesRetention() time.Duration {
	const key = "NOTES_RETENTION"
	v, ok := e.raw(key)
	if !ok {
		return 0
	}
	d, err := time.ParseDuration(v)
	switch {
	case err != nil:
		e.fail(key, "%q is not a Go duration (for example 720h for 30 days; 0 keeps notes forever)", v)
		return 0
	case d != 0 && (d < MinNotesRetention || d > maxNotesRetention):
		e.fail(key, "%s must be 0 (keep notes forever) or between %s and %s", d, MinNotesRetention, maxNotesRetention)
		return 0
	}
	return d
}
