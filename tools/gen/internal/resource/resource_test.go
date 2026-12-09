package resource

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/scratch"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/yamlfmt"
)

// These tests generate into scratch copies of the repository without
// running make generate / go build (Options.SkipThen); `make test-gen`
// covers building, linting and testing the output. Their resource names
// must not be ones tools/gen/testgen generates (it runs these tests in its
// copies).

const probeFields = "url:string,user_id:uuid,api_key:string?,count:int,enabled:bool?,due_at:time"

func copyRepo(t *testing.T) string {
	t.Helper()
	root, err := scratch.Root()
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := scratch.Copy(root, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// tree returns every file under root with its content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		m[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func assertUnchanged(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, b := range before {
		if a, ok := after[p]; !ok {
			t.Errorf("%s was deleted", p)
		} else if a != b {
			t.Errorf("%s was modified", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s was created", p)
		}
	}
}

// migration returns the version the k-th new migration (k = 1, 2, ...)
// gets in root (the tree may already have more than the samples' ones).
func migration(t *testing.T, root string, k int) string {
	t.Helper()
	r, err := New(Spec{Name: "probes", Store: StorePG, Fields: "a:int"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := nextMigration(root, r)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%06d", v+k-1)
}

func gen(t *testing.T, root string, spec Spec, opt Options) (string, error) {
	t.Helper()
	var out bytes.Buffer
	opt.Stdout, opt.Stderr = &out, &out
	opt.SkipThen = true
	err := Run(t.Context(), root, spec, opt)
	return out.String(), err
}

func read(t *testing.T, root, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantErr(t *testing.T, err error, substrings ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error; want one containing %q", substrings)
	}
	for _, s := range substrings {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error does not contain %q:\n%v", s, err)
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	root := copyRepo(t)
	before := tree(t, root)
	v := migration(t, root, 1)
	out, err := gen(t, root, Spec{Name: "probes", Store: StorePG, Fields: probeFields}, Options{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	assertUnchanged(t, before, tree(t, root))
	for _, want := range []string{
		"create  db/migrations/" + v + "_create_probes.up.sql",
		"create  internal/domain/probe.go",
		"create  internal/repository/pg/probe_contract_test.go",
		"modify  api/openapi.yaml",
		"append paths /probes, /probes/{id}",
		"at gen:insert:app-repositories  probeRepo := pg.NewProbeRepository(pgDB)",
		"run     make generate",
		"dry run: nothing was written",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, out)
		}
	}
}

func TestExistingFileWritesNothing(t *testing.T) {
	root := copyRepo(t)
	if err := os.WriteFile(filepath.Join(root, "internal/service/probe.go"), []byte("package service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "probes", Store: StoreDynamo, Fields: probeFields}, Options{})
	wantErr(t, err, "internal/service/probe.go already exists", "nothing was written")
	assertUnchanged(t, before, tree(t, root))
}

// TestNameTakesOverExtensionsWritesNothing: by the naming rule (docs/agents/extending.md
// 「名前の衝突」) a file belongs to the resource with the longest matching name, so a
// new resource note_tags would take over the notes extensions named
// note_tag*.go, and collide with one named exactly note_tag.go. A new
// resource job_postings would own gen job posting's files.
func TestNameTakesOverExtensionsWritesNothing(t *testing.T) {
	root := copyRepo(t)
	for path, content := range map[string]string{
		"internal/service/note_tag.go":       "package service\n\nfunc (s *NoteService) Tag() {}\n",
		"internal/service/note_tag_cloud.go": "package service\n\nfunc (s *NoteService) TagCloud() {}\n",
		"internal/handler/job/posting.go":    "package job\n",
		"internal/handler/cron/posting_x.go": "package cron\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "note_tags", Store: StorePG, Fields: probeFields}, Options{})
	wantErr(t, err,
		`internal/service/note_tag.go already exists as a hand-written extension of resource notes (topic "tag"), and resource note_tags needs this name`,
		`internal/service/note_tag_cloud.go is a hand-written extension of resource notes (topic "tag_cloud") today, but resource note_tags would take it over`,
		"nothing was written")
	_, err = gen(t, root, Spec{Name: "job_postings", Store: StoreDynamo, Fields: probeFields}, Options{})
	wantErr(t, err, `the job "posting" has files named job_posting (internal/app/job_posting_test.go): by the naming rule they would belong to resource job_postings`, "nothing was written")
	_, err = gen(t, root, Spec{Name: "cron_postings", Store: StoreDynamo, Fields: probeFields}, Options{})
	wantErr(t, err, `the cron "posting_x" has files named cron_posting_x`, "nothing was written")
	assertUnchanged(t, before, tree(t, root))
}

func TestExistingResourceWritesNothing(t *testing.T) {
	root := copyRepo(t)
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "notes", Store: StorePG, Fields: "title:string"}, Options{})
	wantErr(t, err,
		"internal/domain/note.go already exists",
		"the table notes seems to exist already",
		"path /notes already exists",
		"operationId createNote already exists",
		"schema components.schemas.Note already exists",
		`"NoteHandler" is already there`,
	)
	assertUnchanged(t, before, tree(t, root))
}

// TestComponentTypeClashWritesNothing: oapi-codegen turns every key of
// components.parameters and components.responses into a Go type of the
// same name (Cursor, ID, Limit, BadRequest, ...), so a resource whose
// schema has that name would only fail later, in make generate's output.
// The check must catch it before writing, in --dry-run too.
func TestComponentTypeClashWritesNothing(t *testing.T) {
	root := copyRepo(t)
	before := tree(t, root)
	for _, c := range []struct{ name, want string }{
		{"cursors", "schema Cursor would generate the Go type Cursor, which components.parameters.Cursor already generates"},
		{"ids", "schema ID would generate the Go type ID, which components.parameters.ID already generates"},
		{"bad_requests", "schema BadRequest would generate the Go type BadRequest, which components.responses.BadRequest already generates"},
	} {
		for _, dry := range []bool{true, false} {
			_, err := gen(t, root, Spec{Name: c.name, Store: StorePG, Fields: "title:string"}, Options{DryRun: dry})
			wantErr(t, err, c.want)
		}
	}
	assertUnchanged(t, before, tree(t, root))
}

func TestDeclarationClashWritesNothing(t *testing.T) {
	root := copyRepo(t)
	// handler.go declares probeInput; a clash with an existing declaration
	// must be found before writing.
	if err := os.WriteFile(filepath.Join(root, "internal/handler/zz.go"), []byte("package handler\n\nfunc probeInput() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "probes", Store: StorePG, Fields: probeFields}, Options{})
	wantErr(t, err, "internal/handler/probe.go would declare probeInput, which internal/handler/zz.go already declares")
	assertUnchanged(t, before, tree(t, root))
}

func TestMissingMarkerWritesNothing(t *testing.T) {
	root := copyRepo(t)
	path := filepath.Join(root, ServerPath)
	src := strings.Replace(read(t, root, ServerPath), "// gen:insert:handler-deps", "", 1)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "probes", Store: StorePG, Fields: probeFields}, Options{})
	wantErr(t, err, `marker "// gen:insert:handler-deps" not found`)
	assertUnchanged(t, before, tree(t, root))
}

func TestMissingStoreVariableWritesNothing(t *testing.T) {
	root := copyRepo(t)
	src := read(t, root, AppPath)
	if !strings.Contains(src, "pgDB, dynamoDB :=") {
		t.Fatalf("%s no longer declares pgDB, dynamoDB; update this test", AppPath)
	}
	src = strings.Replace(src, "pgDB, dynamoDB :=", "pgConn, dynamoDB :=", 1)
	if err := os.WriteFile(filepath.Join(root, AppPath), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	_, err := gen(t, root, Spec{Name: "probes", Store: StorePG, Fields: probeFields}, Options{})
	wantErr(t, err, "no variable pgDB")
	assertUnchanged(t, before, tree(t, root))
	// The dynamo variable is still declared, so a dynamo resource plans fine.
	if _, err := gen(t, root, Spec{Name: "gizmos", Store: StoreDynamo, Fields: probeFields}, Options{DryRun: true}); err != nil {
		t.Fatal(err)
	}
}

func TestSecondResourceAppendsInOrder(t *testing.T) {
	root := copyRepo(t)
	v1, v2 := migration(t, root, 1), migration(t, root, 2)
	for _, s := range []Spec{
		{Name: "probes", Store: StorePG, Fields: probeFields},
		{Name: "sprockets", Store: StorePG, Fields: "label:text"},
		{Name: "gizmos", Store: StoreDynamo, Fields: "size:int?"},
	} {
		if out, err := gen(t, root, s, Options{}); err != nil {
			t.Fatalf("gen %s: %v\n%s", s.Name, err, out)
		}
	}
	files := tree(t, root)
	for _, p := range []string{
		"db/migrations/" + v1 + "_create_probes.up.sql", "db/migrations/" + v1 + "_create_probes.down.sql",
		"db/migrations/" + v2 + "_create_sprockets.up.sql", "db/migrations/" + v2 + "_create_sprockets.down.sql",
		"db/dynamo/gizmos.yaml", "internal/repository/dynamo/gizmo.go",
	} {
		if _, ok := files[p]; !ok {
			t.Errorf("%s not created", p)
		}
	}
	inOrder := func(file string, parts ...string) {
		t.Helper()
		src, last := files[file], -1
		for _, p := range parts {
			i := strings.Index(src, p)
			if i < 0 || i < last {
				t.Errorf("%s: want %q in order; %q is at %d (previous at %d)", file, parts, p, i, last)
				return
			}
			last = i
		}
	}
	inOrder(ServerPath, "BookmarkHandler\n", "ProbeHandler\n", "SprocketHandler\n", "GizmoHandler\n", "// gen:insert:handler-fields")
	inOrder(ServerPath, "ProbeService", "SprocketService", "GizmoService", "// gen:insert:handler-deps")
	inOrder(AppPath, "probeRepo := pg.", "sprocketRepo := pg.", "gizmoRepo := dynamo.NewGizmoRepository(dynamoDB)", "// gen:insert:app-repositories")
	inOrder(AppPath, "gizmoService := service.NewGizmoService(gizmoRepo, service.NoTx{}", "// gen:insert:app-services")
	inOrder(SpecPath, "  /bookmarks/{id}:", "  /probes:", "  /probes/{id}:", "  /sprockets:", "  /gizmos/{id}:", "components:")
	inOrder(SpecPath, "    BookmarkList:", "    Probe:", "    ProbeInput:", "    ProbeList:", "    Sprocket:", "    GizmoList:")

	// The edited spec is in gen fmt's canonical form.
	spec := files[SpecPath]
	canon, err := yamlfmt.Format([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	if string(canon) != spec {
		t.Error("api/openapi.yaml is not canonical after generation")
	}
	// An all-nullable resource has no required list in its input schema.
	if strings.Contains(spec[strings.Index(spec, "    GizmoInput:"):], "required:\n          - size") {
		t.Error("GizmoInput lists a nullable field as required")
	}
}

func TestDefaultStoreFromConfig(t *testing.T) {
	root := copyRepo(t)
	if err := os.WriteFile(filepath.Join(root, ConfigPath), []byte("default_store: dynamo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := gen(t, root, Spec{Name: "probes", Fields: probeFields}, Options{}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "db/dynamo/probes.yaml")); err != nil {
		t.Error("default_store: dynamo did not produce db/dynamo/probes.yaml")
	}

	if err := os.WriteFile(filepath.Join(root, ConfigPath), []byte("default_store: mysql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := gen(t, root, Spec{Name: "sprockets", Fields: "a:int"}, Options{})
	wantErr(t, err, `default_store: "mysql" must be pg or dynamo`)
}

func TestInvalidSpecs(t *testing.T) {
	ok := "title:string"
	for _, tt := range []struct {
		spec Spec
		want []string
	}{
		{Spec{Name: "", Store: StorePG, Fields: ok}, []string{"missing resource name"}},
		{Spec{Name: "Probes", Store: StorePG, Fields: ok}, []string{`resource name "Probes": must be plural snake_case`}},
		{Spec{Name: "probe-things", Store: StorePG, Fields: ok}, []string{"must be plural snake_case"}},
		{Spec{Name: "news", Store: StorePG, Fields: ok}, []string{`cannot derive the singular of "news" safely; pass --singular`}},
		// a singular name: say that the name is the plural
		{Spec{Name: "widget", Store: StorePG, Fields: ok}, []string{`the resource name is the PLURAL: gen resource widgets`}},
		{Spec{Name: "user_profile", Store: StorePG, Fields: ok}, []string{`gen resource user_profiles`}},
		{Spec{Name: "news", Singular: "news", Store: StorePG, Fields: ok}, []string{"must differ from the resource name"}},
		{Spec{Name: "news", Singular: "NewsItem", Store: StorePG, Fields: ok}, []string{`--singular "NewsItem": must be snake_case`}},
		{Spec{Name: "types", Store: StorePG, Fields: ok}, []string{`singular "type" is a Go keyword`}},
		{Spec{Name: "users", Singular: "string", Store: StorePG, Fields: ok}, []string{`singular "string" is a Go keyword or predeclared identifier`}},
		{Spec{Name: "user", Store: StorePG, Fields: ok}, []string{"PostgreSQL reserved word"}},
		{Spec{Name: "schema_migrations", Store: StorePG, Fields: ok}, []string{"is reserved"}},
		{Spec{Name: "dynamo", Store: StoreDynamo, Fields: ok}, []string{"is reserved"}},
		{Spec{Name: "jobs", Store: StorePG, Fields: ok}, []string{`resource name "jobs" is reserved: its singular "job" names the files of gen job`}},
		{Spec{Name: "crons", Store: StorePG, Fields: ok}, []string{`its singular "cron" names the files of gen cron`}},
		{Spec{Name: "probes", Store: "mysql", Fields: ok}, []string{`--store="mysql": must be pg or dynamo`}},
		{Spec{Name: "probes", Store: StorePG, Fields: ""}, []string{"--fields is required"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "title"}, []string{`"title": want name:type`}},
		{Spec{Name: "probes", Store: StorePG, Fields: "title:varchar"}, []string{`unknown type "varchar"`, "string, text, int, bool, time, uuid"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "title:string??"}, []string{`unknown type "string?"`}},
		{Spec{Name: "probes", Store: StorePG, Fields: "Title:string"}, []string{"field name must be snake_case"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "a1b:string"}, []string{"field name must be snake_case"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "id:uuid"}, []string{"id, created_at and updated_at are reserved"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "created_at:time"}, []string{"are reserved"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "gsi_x:string"}, []string{"gsi_ are reserved"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "order:int"}, []string{`"order" is a PostgreSQL reserved word`}},
		{Spec{Name: "probes", Store: StorePG, Fields: "a:int,a:text"}, []string{`"a" appears twice`}},
		{Spec{Name: "probes", Store: StorePG, Fields: "i_d:int"}, []string{"its Go name ID collides"}},
		{Spec{Name: "probes", Store: StorePG, Fields: "x:int,y:bad,Z:int"}, []string{`unknown type "bad"`, `"Z:int": field name`}},
	} {
		_, err := New(tt.spec)
		if err == nil {
			t.Errorf("New(%+v): no error, want %q", tt.spec, tt.want)
			continue
		}
		for _, w := range tt.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("New(%+v):\n%v\nwant it to contain %q", tt.spec, err, w)
			}
		}
	}
}

func TestNames(t *testing.T) {
	r, err := New(Spec{Name: "api_keys", Store: StorePG, Fields: "user_id:uuid"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{"Singular": r.Singular, "PluralGo": r.PluralGo, "Go": r.Go, "Lower": r.Lower, "Human": r.Human, "A": r.A, "PGModel": r.PGModel}
	want := map[string]string{"Singular": "api_key", "PluralGo": "APIKeys", "Go": "APIKey", "Lower": "apiKey", "Human": "api key", "A": "an", "PGModel": "APIKey"}
	if !maps.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}

	r, err = New(Spec{Name: "news", Singular: "news_item", Store: StorePG, Fields: "title:string"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Go != "NewsItem" || r.PGModel != "News" {
		t.Errorf("news: Go %s, PGModel %s; want NewsItem, News (sqlc names the model after the table)", r.Go, r.PGModel)
	}
	files := r.Files()
	if !slices.Contains(files, "internal/domain/news_item.go") || !slices.Contains(files, "db/queries/news.sql") {
		t.Errorf("files = %v", files)
	}
}
