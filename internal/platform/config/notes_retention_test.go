package config

import (
	"strings"
	"testing"
	"time"
)

func TestNotesRetention(t *testing.T) {
	tests := []struct {
		value   string
		want    time.Duration
		wantErr string
	}{
		{value: "", want: 0}, // default: keep notes forever
		{value: "0", want: 0},
		{value: "720h", want: 720 * time.Hour},
		{value: "24h", want: 24 * time.Hour},
		{value: "23h59m", wantErr: "must be 0 (keep notes forever) or between 24h0m0s"},
		{value: "30m", wantErr: "must be 0"},
		{value: "-720h", wantErr: "must be 0"},
		{value: "30d", wantErr: "is not a Go duration"},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			lookup := mapLookup(map[string]string{"NOTES_RETENTION": tt.value})
			// Every entrypoint that builds services reads it.
			for name, load := range map[string]func(LookupFunc) (Services, error){
				"api":    func(l LookupFunc) (Services, error) { c, err := loadAPI(l); return c.Services, err },
				"worker": func(l LookupFunc) (Services, error) { c, err := loadWorker(l); return c.Services, err },
				"cron":   func(l LookupFunc) (Services, error) { c, err := loadCron(l); return c.Services, err },
			} {
				got, err := load(lookup)
				if tt.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), "NOTES_RETENTION: ") || !strings.Contains(err.Error(), tt.wantErr) {
						t.Errorf("%s: error = %v, want %q", name, err, tt.wantErr)
					}
					continue
				}
				if err != nil || got.NotesRetention != tt.want {
					t.Errorf("%s: %v, %v; want %v", name, got.NotesRetention, err, tt.want)
				}
			}
		})
	}
}
