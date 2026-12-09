package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/handler/job"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
	"github.com/bankai-tensei/go-keyway/internal/repository/memory"
	"github.com/bankai-tensei/go-keyway/internal/service"
	"github.com/bankai-tensei/go-keyway/internal/service/servicetest"
)

// indexNoteApp is the services wired as newCore wires them in JOB_MODE=inline
// (registry → enqueuer → services → registered jobs), on memory stores.
type indexNoteApp struct {
	deps  handler.Deps
	jobs  *job.Registry
	index *servicetest.NoteIndex
	logs  *bytes.Buffer // service and job logs
}

func newIndexNoteApp(t *testing.T) *indexNoteApp {
	t.Helper()
	a := &indexNoteApp{jobs: job.NewRegistry(), index: servicetest.NewNoteIndex(), logs: &bytes.Buffer{}}
	log := logger.New(a.logs, slog.LevelDebug)
	enq, _, err := newJobEnqueuer(config.Jobs{Mode: config.JobModeInline}, aws.Config{}, a.jobs, log)
	if err != nil {
		t.Fatal(err)
	}
	notes := memory.New(func(x domain.Note) uuid.UUID { return x.ID })
	a.deps = handler.Deps{
		NoteService: service.NewNoteService(notes, service.NoTx{}, servicetest.NewClock().Now, servicetest.IDs(), enq, a.index, 0, log),
	}
	registerJobs(a.jobs, a.deps)
	if err := a.jobs.Err(); err != nil {
		t.Fatal(err)
	}
	return a
}

// TestJob_IndexNote dispatches the index_note job through the registry, as
// the worker does: the payload decodes and the job's effect is visible.
func TestJob_IndexNote(t *testing.T) {
	a := newIndexNoteApp(t)
	n, err := a.deps.NoteService.Create(t.Context(), service.NoteInput{Title: "a b", Body: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.deps.NoteService.Delete(t.Context(), n.ID); err != nil { // inline: index row removed again
		t.Fatal(err)
	}
	body := []byte(`{"note_id":"` + n.ID.String() + `"}`)
	if err := a.jobs.Dispatch(t.Context(), domain.IndexNoteJob{}.JobName(), body); err != nil {
		t.Fatalf("index_note for a deleted note = %v, want nil", err)
	}
	if a.index.Len() != 0 {
		t.Fatalf("%d index rows, want 0", a.index.Len())
	}
}

// TestIndexNoteInlineFromHTTP is the local stand-in for the deployed smoke
// test: POST /notes through the real router and middleware → the job runs
// through the inline enqueuer and the worker's dispatcher → its row exists,
// and every log line of the job carries the request ID the client got.
func TestIndexNoteInlineFromHTTP(t *testing.T) {
	a := newIndexNoteApp(t)
	h := newTestAPI(t, a.deps)

	rec := h.do(t, http.MethodPost, "/notes", api.NoteInput{Title: "three word title", Body: "and two"})
	created := expectJSON[api.Note](t, rec, http.StatusCreated)
	requestID := rec.Header().Get("X-Request-Id")
	if requestID == "" {
		t.Fatal("no X-Request-Id")
	}

	if row, ok := a.index.Row(created.ID); !ok || row.WordCount != 5 {
		t.Fatalf("index row = %+v, %v; want word_count 5", row, ok)
	}

	var jobLines int
	sc := bufio.NewScanner(bytes.NewReader(a.logs.Bytes()))
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("log line %q: %v", sc.Text(), err)
		}
		if rec["level"] == "ERROR" {
			t.Errorf("error logged: %s", sc.Text())
		}
		if rec["request_id"] != requestID {
			t.Errorf("job log line without the request ID %s: %s", requestID, sc.Text())
		}
		if rec["msg"] == "note indexed" && rec["note_id"] == created.ID.String() {
			jobLines++
		}
	}
	if jobLines != 1 {
		t.Errorf("%d \"note indexed\" lines for %s, want 1:\n%s", jobLines, created.ID, a.logs)
	}
	if !bytes.Contains(h.logs.Bytes(), []byte(`"request_id":"`+requestID+`"`)) {
		t.Errorf("access log has no request_id %s:\n%s", requestID, h.logs)
	}
}
