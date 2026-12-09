package samples

import (
	"path"
	"strings"
)

// ExamplesDir holds copies of the samples' instructive files, as text, so
// the patterns they show (a job enqueued after the commit, an idempotent
// job, a batched cron with a time budget, a test double, a concurrency
// test on a real database) stay readable after `gen remove-samples`, which
// leaves this directory alone. The copies end in .txt: nothing builds,
// formats or lints them (go, gofmt, golangci-lint, nolintguard and gen
// check only look at *.go; sqlc only at db/queries). The agent docs and the
// generators' messages refer to the copies, never to the sample files,
// so every reference survives the removal.
//
// While the samples exist, samples_test.go (TestExamples) requires every
// copy to equal ExampleContent of its sample; after changing a sample, run
//
//	go test ./tools/gen/internal/samples -run TestSum -update
//
// which rewrites samples.sum and the copies.
const ExamplesDir = "docs/examples"

// Examples are the sample files copied to ExamplesDir. Each is also in
// Files (the copies are of the template's content).
var Examples = []string{
	// job index_note: enqueue after the commit, idempotent job, test double
	"internal/domain/job_index_note.go",
	"internal/handler/job/index_note.go",
	"internal/service/note.go",
	"internal/service/note_index.go",
	"internal/service/note_index_test.go",
	"internal/service/servicetest/note_index.go",
	"internal/app/job_index_note_test.go",
	"db/migrations/000002_create_note_index.up.sql",
	"db/queries/note_index.sql",
	"internal/repository/pg/note_index.go",
	"internal/repository/pg/note_index_contract_test.go",
	// cron cleanup: batched deletes inside a time budget
	"internal/handler/cron/cleanup.go",
	"internal/service/note_cleanup.go",
	"internal/service/note_cleanup_test.go",
	"internal/app/cron_cleanup_test.go",
	"db/migrations/000003_create_notes_created_at_idx.up.sql",
	// a service on real repositories under concurrency (docs/agents/testing.md 「実 DB で service を確かめる」)
	"internal/app/note_contract_test.go",
}

// ExamplePath is where the copy of the sample file f is kept.
func ExamplePath(f string) string {
	return ExamplesDir + "/" + f + ".txt"
}

// ExampleContent is the copy of the sample file f with content src: a
// header naming the original, then src unchanged.
func ExampleContent(f string, src []byte) []byte {
	comment := "// "
	if path.Ext(f) == ".sql" {
		comment = "-- "
	}
	header := []string{
		"Copy of " + f + " from the template's samples, kept as an example after",
		"`go run ./tools/gen remove-samples` deletes the samples. Not compiled (.txt).",
		"Which pattern it shows: docs/agents/template.md 「サンプルの見本」.",
		"While the samples exist, it is kept equal to the sample by",
		"go test ./tools/gen/internal/samples (TestExamples).",
	}
	var b strings.Builder
	for _, l := range header {
		b.WriteString(comment + l + "\n")
	}
	b.WriteString("\n")
	b.Write(src)
	return []byte(b.String())
}
