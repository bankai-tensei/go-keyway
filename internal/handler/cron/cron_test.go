package cron_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/handler/cron"
)

func TestDispatch(t *testing.T) {
	r := cron.NewRegistry()
	var got cron.Event
	r.Register("cleanup", func(_ context.Context, ev cron.Event) error { got = ev; return nil })
	boom := errors.New("boom")
	r.Register("report", func(context.Context, cron.Event) error { return boom })
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.FixedZone("JST", 9*3600))
	if err := r.Dispatch(t.Context(), "cleanup", at); err != nil {
		t.Fatal(err)
	}
	if got.Name != "cleanup" || !got.ScheduledTime.Equal(at) || got.ScheduledTime.Location() != time.UTC {
		t.Errorf("event = %+v, want cleanup at %v in UTC", got, at)
	}
	if err := r.Dispatch(t.Context(), "report", at); !errors.Is(err, boom) {
		t.Errorf("handler error = %v, want boom", err)
	}
	err := r.Dispatch(t.Context(), "nope", at)
	if !errors.Is(err, cron.ErrUnknownCron) || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("unknown cron: err = %v", err)
	}
	if names := r.Names(); !slices.Equal(names, []string{"cleanup", "report"}) {
		t.Errorf("Names = %v", names)
	}
}

func TestRegisterProblemsAreReportedByErr(t *testing.T) {
	r := cron.NewRegistry()
	ok := func(context.Context, cron.Event) error { return nil }
	r.Register("cleanup", ok)
	r.Register("cleanup", ok)
	r.Register("Clean Up", ok)
	r.Register("report", nil)
	err := r.Err()
	if err == nil {
		t.Fatal("Err() = nil")
	}
	for _, want := range []string{`cron "cleanup": registered twice`, `cron "Clean Up": name must match`, `cron "report": nil handler`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Err() = %q, want it to contain %q", err, want)
		}
	}
}
