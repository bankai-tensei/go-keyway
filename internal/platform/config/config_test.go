package config

import (
	"log/slog"
	"strings"
	"testing"
)

func mapLookup(m map[string]string) LookupFunc {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoadAPI(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    API
		wantErr []string // substrings that must all appear in the error
	}{
		{
			name: "defaults",
			env:  map[string]string{},
			want: API{Port: 8080, LogLevel: slog.LevelInfo, MaxBodyBytes: 1 << 20, Postgres: defaultPostgres},
		},
		{
			name: "empty values take defaults",
			env:  map[string]string{"API_PORT": "", "LOG_LEVEL": "  "},
			want: API{Port: 8080, LogLevel: slog.LevelInfo, MaxBodyBytes: 1 << 20, Postgres: defaultPostgres},
		},
		{
			name: "explicit values",
			env:  map[string]string{"API_PORT": "9001", "LOG_LEVEL": "debug", "API_MAX_BODY_BYTES": "2048"},
			want: API{Port: 9001, LogLevel: slog.LevelDebug, MaxBodyBytes: 2048, Postgres: defaultPostgres},
		},
		{
			name:    "invalid values are all reported",
			env:     map[string]string{"API_PORT": "abc", "LOG_LEVEL": "verbose", "API_MAX_BODY_BYTES": "0"},
			wantErr: []string{"API_PORT", "LOG_LEVEL", "API_MAX_BODY_BYTES"},
		},
		{
			name:    "port out of range",
			env:     map[string]string{"API_PORT": "70000"},
			wantErr: []string{"API_PORT: 70000 is out of range"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadAPI(mapLookup(tt.env))
			if len(tt.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want error, got %+v", got)
				}
				for _, s := range tt.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not contain %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tt.want.Dynamo = defaultDynamo // the DynamoDB variables are covered by TestDynamo
			tt.want.Jobs = defaultJobs     // the job variables are covered by TestJobs
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
