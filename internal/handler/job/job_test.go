package job_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/handler/job"
)

type pingJob struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

func (pingJob) JobName() string { return "ping" }

type otherPingJob struct{}

func (otherPingJob) JobName() string { return "ping" } // same name as pingJob

type badNameJob struct{}

func (badNameJob) JobName() string { return "Bad-Name" }

func TestDispatchDecodesIntoTheRegisteredType(t *testing.T) {
	r := job.NewRegistry()
	var got pingJob
	job.Register(r, func(_ context.Context, p pingJob) error { got = p; return nil })
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	// Unknown fields are ignored (a newer producer must not break an older worker).
	if err := r.Dispatch(t.Context(), "ping", []byte(`{"id":"a1","count":3,"added_later":true}`)); err != nil {
		t.Fatal(err)
	}
	if got != (pingJob{ID: "a1", Count: 3}) {
		t.Errorf("handler got %+v", got)
	}
	if !r.Has("ping") || r.Has("pong") {
		t.Errorf("Has: ping=%v pong=%v", r.Has("ping"), r.Has("pong"))
	}
	if names := r.Names(); !slices.Equal(names, []string{"ping"}) {
		t.Errorf("Names = %v", names)
	}
}

func TestDispatchErrors(t *testing.T) {
	r := job.NewRegistry()
	boom := errors.New("boom")
	job.Register(r, func(context.Context, pingJob) error { return boom })

	tests := []struct {
		name, job, body string
		want            error
	}{
		{"unknown job", "pong", `{}`, job.ErrUnknownJob},
		{"not JSON", "ping", `nope`, job.ErrBadPayload},
		{"wrong type", "ping", `{"count":"three"}`, job.ErrBadPayload},
		{"not an object", "ping", `null`, job.ErrBadPayload},
		{"empty body", "ping", ``, job.ErrBadPayload},
		{"handler error passes through", "ping", `{}`, boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := r.Dispatch(t.Context(), tt.job, []byte(tt.body))
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if !errors.Is(tt.want, boom) && !strings.Contains(err.Error(), `"`+tt.job+`"`) {
				t.Errorf("error %q does not name the job %q", err, tt.job)
			}
			if errors.Is(tt.want, job.ErrUnknownJob) && errors.Is(err, job.ErrBadPayload) {
				t.Error("unknown job and bad payload must be distinct")
			}
		})
	}
}

func TestRegisterProblemsAreReportedByErr(t *testing.T) {
	r := job.NewRegistry()
	job.Register(r, func(context.Context, pingJob) error { return nil })
	job.Register(r, func(context.Context, otherPingJob) error { return nil }) // duplicate name
	job.Register(r, func(context.Context, badNameJob) error { return nil })
	job.Register[pingJob](r, nil)
	err := r.Err()
	if err == nil {
		t.Fatal("Err() = nil, want registration errors")
	}
	for _, want := range []string{`job "ping" (job_test.otherPingJob): registered twice`, `job "Bad-Name"`, `job "ping": nil handler`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Err() = %q, want it to contain %q", err, want)
		}
	}
	// The first registration stays in effect.
	if names := r.Names(); !slices.Equal(names, []string{"ping"}) {
		t.Errorf("Names = %v", names)
	}
}

var _ domain.JobPayload = pingJob{}
