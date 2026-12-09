package samples

// The manifest: everything `gen remove-samples` deletes or edits. It is the
// only description of what a sample is; nothing is guessed from names at
// run time. samples_test.go keeps it complete: a file that looks like it
// belongs to a sample (by name, or because it still refers to a sample
// after the removal) and is not listed here fails the test.

// Names are the samples, for messages.
var Names = []string{
	"resource notes (pg)",
	"resource bookmarks (dynamo)",
	"job index_note",
	"cron cleanup",
}

// Services are the samples' services, as --service of gen job / gen cron
// names them (tools/gen/testgen skips its jobs and crons for them in a
// tree without samples).
var Services = []string{"note", "bookmark"}

// Files are the samples' own files. They are deleted only if they are
// exactly the template's (samples.sum holds their SHA-256): a modified
// sample is someone's work, and remove-samples refuses rather than delete
// it. After changing a sample in the template, run
//
//	go test ./tools/gen/internal/samples -run TestSum -update
var Files = []string{
	// resource notes (pg) and its hand-written extensions (index, cleanup)
	"db/migrations/000001_create_notes.down.sql",
	"db/migrations/000001_create_notes.up.sql",
	"db/migrations/000002_create_note_index.down.sql",
	"db/migrations/000002_create_note_index.up.sql",
	"db/migrations/000003_create_notes_created_at_idx.down.sql",
	"db/migrations/000003_create_notes_created_at_idx.up.sql",
	"db/queries/note_index.sql",
	"db/queries/notes.sql",
	"internal/app/note_contract_test.go",
	"internal/app/note_test.go",
	"internal/domain/note.go",
	"internal/handler/note.go",
	"internal/platform/config/notes_retention.go",
	"internal/platform/config/notes_retention_test.go",
	"internal/repository/contracttest/note.go",
	"internal/repository/pg/note.go",
	"internal/repository/pg/note_contract_test.go",
	"internal/repository/pg/note_index.go",
	"internal/repository/pg/note_index_contract_test.go",
	"internal/service/note.go",
	"internal/service/note_cleanup.go",
	"internal/service/note_cleanup_test.go",
	"internal/service/note_index.go",
	"internal/service/note_index_test.go",
	"internal/service/note_test.go",
	"internal/service/servicetest/note.go",
	"internal/service/servicetest/note_index.go",
	// resource bookmarks (dynamo)
	"db/dynamo/bookmarks.yaml",
	"infra/bookmarks_table_test.go",
	"internal/app/bookmark_test.go",
	"internal/domain/bookmark.go",
	"internal/handler/bookmark.go",
	"internal/repository/contracttest/bookmark.go",
	"internal/repository/dynamo/bookmark.go",
	"internal/repository/dynamo/bookmark_contract_test.go",
	"internal/service/bookmark.go",
	"internal/service/bookmark_test.go",
	"internal/service/servicetest/bookmark.go",
	// job index_note
	"internal/app/job_index_note_test.go",
	"internal/domain/job_index_note.go",
	"internal/handler/job/index_note.go",
	// cron cleanup
	"internal/app/cron_cleanup_test.go",
	"internal/handler/cron/cleanup.go",
}

// templateOnly is a file or directory that exists for the template itself
// and only makes sense while the samples exist. It is deleted whatever its
// content (it is tooling, not a sample someone may have built on).
type templateOnly struct {
	Path string // slash path; a directory means every file under it
	Why  string
}

// TemplateOnly lists them.
var TemplateOnly = []templateOnly{
	{"tools/gen/roundtrip", "compares the samples with the generators' output (docs/agents/template.md); without samples there is nothing to compare"},
	{"tools/gen/internal/resource/resource_test.go", "the gen resource tests use the samples (notes, bookmarks) as fixtures; make test-gen still runs gen resource end to end"},
	{"tools/gen/internal/jobcron/jobcron_test.go", "the gen job / gen cron tests use the samples (service note and bookmark, job index_note, cron cleanup) as fixtures; make test-gen still runs gen job and gen cron end to end"},
}

// lineEdit removes one line from a shared file. The comparison ignores
// whitespace (gofmt realigns a struct when a field is added), and the line
// must occur exactly once.
type lineEdit struct {
	File string
	Line string
}

// Lines are the samples' wiring in shared files: what `gen resource`,
// `gen job` and `gen cron` inserted at the gen:insert markers, plus the
// sample's configuration field.
var Lines = []lineEdit{
	{"internal/handler/server.go", "NoteHandler"},
	{"internal/handler/server.go", "BookmarkHandler"},
	{"internal/handler/server.go", "NoteService *service.NoteService"},
	{"internal/handler/server.go", "BookmarkService *service.BookmarkService"},
	{"internal/handler/server.go", "NoteHandler: NewNoteHandler(deps.NoteService),"},
	{"internal/handler/server.go", "BookmarkHandler: NewBookmarkHandler(deps.BookmarkService),"},
	{"internal/app/api.go", "noteRepo := pg.NewNoteRepository(pgDB)"},
	{"internal/app/api.go", "bookmarkRepo := dynamo.NewBookmarkRepository(dynamoDB)"},
	{"internal/app/api.go", "noteService := service.NewNoteService(noteRepo, pgDB, service.Now, service.NewID, jobs, pg.NewNoteIndexRepository(pgDB), cfg.NotesRetention, log)"},
	{"internal/app/api.go", "bookmarkService := service.NewBookmarkService(bookmarkRepo, service.NoTx{}, service.Now, service.NewID)"},
	{"internal/app/api.go", "NoteService: noteService,"},
	{"internal/app/api.go", "BookmarkService: bookmarkService,"},
	{"internal/app/jobs.go", "job.Register(r, job.IndexNote(s.NoteService))"},
	{"internal/app/cron.go", `r.Register("cleanup", cron.Cleanup(s.NoteService))`},
	{"infra/stack.go", `k.addJob("index_note")`},
	{"infra/stack.go", `k.addCron("cleanup", "rate(1 hour)")`},
	{"internal/platform/config/services.go", "// NotesRetention is NOTES_RETENTION, the sample cron cleanup's setting"},
	{"internal/platform/config/services.go", "// (notes_retention.go)."},
	{"internal/platform/config/services.go", "NotesRetention time.Duration"},
	{"internal/platform/config/services.go", "NotesRetention: e.notesRetention(),"},
}

// textEdit replaces text in a file. Old must occur exactly once, or with
// All at least once (every occurrence is replaced).
type textEdit struct {
	File     string
	Old, New string
	All      bool
	Why      string
}

// Texts are the other mentions of the samples outside their files.
var Texts = []textEdit{
	{
		File: ".env.example",
		Old: `# Business rules (read by internal/platform/config: LoadAPI, LoadWorker, LoadCron).
# The hourly cleanup cron deletes notes older than NOTES_RETENTION (from
# created_at), with their note_index rows. 0 (default) keeps notes forever;
# otherwise a Go duration of at least 24h, e.g. 720h for 30 days.
# NOTES_RETENTION=0

`,
		Why: "the cron cleanup's setting",
	},
	{
		File: "api/openapi.yaml",
		Old: `

    Retention of notes: when the server sets NOTES_RETENTION (a duration,
    e.g. 720h), notes are deleted automatically once they are older than
    that, measured from created_at, by an hourly cleanup. By default
    (NOTES_RETENTION unset or 0) notes are kept until deleted.
`,
		New: "\n",
		Why: "the cron cleanup's behaviour, documented for API clients",
	},
	{
		File: "tools/lint/selftest/main.go",
		Old:  "api.GetNote404ApplicationProblemPlusJSONResponse",
		New:  "api.GetHealthz500ApplicationProblemPlusJSONResponse",
		All:  true,
		Why:  "the forbidigo cases use the generated error response types of GET /notes/{id}; GET /healthz has a 500 type",
	},
	{
		File: "tools/lint/selftest/main.go",
		Old:  "api.GetNote500ApplicationProblemPlusJSONResponse",
		New:  "api.GetHealthz500ApplicationProblemPlusJSONResponse",
		All:  true,
		Why:  "as above",
	},
	{
		File: "tools/lint/selftest/main.go",
		Old:  "api.GetNote200JSONResponse",
		New:  "api.GetHealthz200JSONResponse",
		All:  true,
		Why:  "as above (the must-not-fire case)",
	},
}

// goFormat says how an edited Go file is reformatted: "imports" also drops
// the imports the removed lines used (gofile.Format), "gofmt" leaves the
// imports alone (gofile.Gofmt: infra/stack.go imports packages whose name
// is not the last path element).
var goFormat = map[string]string{
	"internal/handler/server.go":           "imports",
	"internal/app/api.go":                  "imports",
	"internal/platform/config/services.go": "imports",
	"internal/app/jobs.go":                 "gofmt",
	"internal/app/cron.go":                 "gofmt",
	"infra/stack.go":                       "gofmt",
	"tools/lint/selftest/main.go":          "gofmt",
}

// OpenAPIPaths and OpenAPISchemas are removed from api/openapi.yaml.
var (
	OpenAPIPaths   = []string{"/notes", "/notes/{id}", "/bookmarks", "/bookmarks/{id}"}
	OpenAPISchemas = []string{"Note", "NoteInput", "NoteList", "Bookmark", "BookmarkInput", "BookmarkList"}
)

// Docs hold prose about the samples between the lines
//
//	<!-- sample -->
//	<!-- /sample -->
//
// remove-samples deletes those blocks, markers included. Text outside the
// blocks must stay true without the samples (examples that use their names
// are fine: they show what the generators produce). Every Markdown file
// with a block is listed (TestDocsListsEveryBlock), and each listed file
// has at least one.
var Docs = []string{
	"README.md",
	"docs/agents/extending.md",
	"docs/agents/gen.md",
	"docs/agents/jobs-cron.md",
	"docs/agents/runtime.md",
	"docs/agents/template.md",
	"docs/agents/testing.md",
	"docs/agents/transactions.md",
}

// Created are the files the removal adds: db/embed.go embeds
// db/migrations, which must not be empty (.gitkeep is ignored by the
// migration runner and by migrationlint).
var Created = []string{"db/migrations/.gitkeep"}
