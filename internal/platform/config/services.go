package config

import "time"

// Services configures the business rules of the services. Every entrypoint
// that builds services embeds it (like Jobs), so a service is configured the
// same way in api, worker and cron. Add a field here and read it in
// services(), one helper method per variable (validated like the others:
// e.fail reports a bad value at startup).
type Services struct {
	// NotesRetention is NOTES_RETENTION, the sample cron cleanup's setting
	// (notes_retention.go).
	NotesRetention time.Duration
}

func (e *env) services() Services {
	return Services{
		NotesRetention: e.notesRetention(),
	}
}
