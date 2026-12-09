package app

import (
	"errors"
	"testing"
)

// Usage errors are reported before the database is touched.
func TestMigratorRunUsage(t *testing.T) {
	m := &Migrator{}
	for _, args := range [][]string{
		nil,
		{"bogus"},
		{"up", "extra"},
		{"version", "1"},
		{"force"},
		{"force", "three"},
		{"force", "1", "2"},
		{"unlock", "now"},
	} {
		if err := m.Run(t.Context(), args); !errors.Is(err, ErrMigrateUsage) {
			t.Errorf("Run(%q) = %v, want ErrMigrateUsage", args, err)
		}
	}
}
