package resource

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/dynamogen"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/gofile"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/owners"
	"github.com/bankai-tensei/go-keyway/tools/gen/internal/plan"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").ParseFS(templateFS, "templates/*.tmpl"))

// Shared files the generator edits.
const (
	SpecPath      = "api/openapi.yaml"
	ServerPath    = "internal/handler/server.go"
	AppPath       = "internal/app/api.go"
	MigrationsDir = "db/migrations"
)

// target is one file the resource consists of: its path and template.
type target struct {
	Path     string
	Template string
}

// targets lists the resource's own files (excluding the migration, whose
// number depends on the tree).
func (r *Resource) targets() []target {
	s := r.Singular
	ts := []target{
		{"internal/domain/" + s + ".go", "domain.go.tmpl"},
		{"internal/service/" + s + ".go", "service.go.tmpl"},
		{"internal/service/" + s + "_test.go", "service_test.go.tmpl"},
		{"internal/service/servicetest/" + s + ".go", "servicetest.go.tmpl"},
		{"internal/handler/" + s + ".go", "handler.go.tmpl"},
		{"internal/app/" + s + "_test.go", "app_test.go.tmpl"},
		{"internal/repository/contracttest/" + s + ".go", "contracttest.go.tmpl"},
	}
	switch r.Store {
	case StorePG:
		ts = append(ts,
			target{"db/queries/" + r.Plural + ".sql", "queries.sql.tmpl"},
			target{"internal/repository/pg/" + s + ".go", "pg_repository.go.tmpl"},
			target{"internal/repository/pg/" + s + "_contract_test.go", "pg_contract_test.go.tmpl"},
		)
	case StoreDynamo:
		ts = append(ts,
			target{dynamogen.SpecDir + "/" + r.Plural + ".yaml", "dynamo.yaml.tmpl"},
			target{"internal/repository/dynamo/" + s + ".go", "dynamo_repository.go.tmpl"},
			target{"internal/repository/dynamo/" + s + "_contract_test.go", "dynamo_contract_test.go.tmpl"},
		)
	}
	return ts
}

// Files returns the slash paths of the resource's own files (not the
// migration), for tools that strip a resource (tools/gen/roundtrip).
func (r *Resource) Files() []string {
	var out []string
	for _, t := range r.targets() {
		out = append(out, t.Path)
	}
	return out
}

// MigrationName is the migration's name without version and suffix.
func (r *Resource) MigrationName() string { return "create_" + r.Plural }

// Columns, Params and SetList are the column lists of db/queries.
func (r *Resource) Columns() string {
	cols := []string{"id"}
	for _, f := range r.Fields {
		cols = append(cols, f.Name)
	}
	return strings.Join(append(cols, "created_at", "updated_at"), ", ")
}

// Params is Columns as sqlc named parameters.
func (r *Resource) Params() string {
	return "@" + strings.ReplaceAll(r.Columns(), ", ", ", @")
}

// SetList is the SET clause of the update query.
func (r *Resource) SetList() string {
	var sets []string
	for _, c := range strings.Split(r.Columns(), ", ")[1:] {
		sets = append(sets, c+" = @"+c)
	}
	return strings.Join(sets, ", ")
}

func render(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("template %s: %w", name, err)
	}
	return buf.Bytes(), nil
}

// insertion is one line added at a gen:insert marker.
type insertion struct {
	file, marker, line string
}

// wiring returns the lines the resource adds at the markers, in marker
// order, and the imports internal/app needs.
func (r *Resource) wiring() []insertion {
	db, tx := "pgDB", "pgDB"
	if r.Store == StoreDynamo {
		db, tx = "dynamoDB", "service.NoTx{}"
	}
	g, l := r.Go, r.Lower
	parents := ""
	for _, t := range r.Parents() {
		parents += ", " + t.Lower + "Repo"
	}
	return []insertion{
		{ServerPath, "handler-fields", g + "Handler"},
		{ServerPath, "handler-deps", g + "Service *service." + g + "Service"},
		{ServerPath, "handler-init", g + "Handler: New" + g + "Handler(deps." + g + "Service),"},
		{AppPath, "app-repositories", l + "Repo := " + string(r.Store) + ".New" + g + "Repository(" + db + ")"},
		{AppPath, "app-services", l + "Service := service.New" + g + "Service(" + l + "Repo, " + tx + ", service.Now, service.NewID" + parents + ")"},
		{AppPath, "app-handler-deps", g + "Service: " + l + "Service,"},
	}
}

// repositoryImport is the package internal/app needs for the repository.
func (r *Resource) repositoryImport() string {
	return gofile.LocalPrefix + "/internal/repository/" + string(r.Store)
}

// Build computes the full plan for r under root and checks that it can be
// applied: every target is absent, every marker present exactly once, the
// OpenAPI paths, schemas and operationIds are free, no Go declaration
// clashes, and the migration number is free. Nothing is written.
func Build(root string, r *Resource) (*plan.Plan, error) {
	p := &plan.Plan{
		Title: fmt.Sprintf("resource %s --store=%s --fields %q", r.Plural, r.Store, r.FieldSpec),
		Then: [][]string{
			{"make", "generate"},
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./internal/..."},
		},
		Snapshot: []string{"internal/gen", dynamogen.InfraFile, SpecPath},
		// On the unmodified tree too: a failure afterwards is then the
		// generator's only if these passed before (plan.Apply).
		PreCheck: [][]string{
			{"go", "build", "./..."},
			{"go", "vet", "-tags", "contract", "./internal/..."},
		},
	}
	var errs []error

	if err := resolveRefs(root, r); err != nil {
		errs = append(errs, err)
	}
	if r.Store == StorePG {
		version, err := nextMigration(root, r)
		if err != nil {
			errs = append(errs, err)
		} else {
			r.Migration = fmt.Sprintf("%06d", version)
			type migration struct {
				name, tmpl string
				data       any
			}
			ms := []migration{{r.MigrationName(), "migration", r}}
			for _, f := range r.RefFields() {
				ms = append(ms, migration{r.RefIndexMigrationName(f), "migration_ref_idx", refIndex{r, f}})
			}
			for i, m := range ms {
				base := fmt.Sprintf("%s/%06d_%s", MigrationsDir, version+i, m.name)
				for _, dir := range []string{"up", "down"} {
					b, err := render(m.tmpl+"."+dir+".sql.tmpl", m.data)
					if err != nil {
						return nil, err
					}
					p.Creates = append(p.Creates, plan.Create{Path: base + "." + dir + ".sql", Content: b})
				}
			}
		}
	}
	for _, t := range r.targets() {
		b, err := render(t.Template, r)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(t.Path, ".go") {
			if b, err = gofile.Format(t.Path, b); err != nil {
				return nil, fmt.Errorf("generator bug: %w", err)
			}
		}
		if strings.HasSuffix(t.Path, ".yaml") {
			if _, err := dynamogen.Parse(t.Path, b); err != nil {
				errs = append(errs, err)
			}
		}
		p.Creates = append(p.Creates, plan.Create{Path: t.Path, Content: b})
	}
	if err := p.CheckAbsent(root); err != nil {
		errs = append(errs, err)
	}
	if err := checkNames(root, r); err != nil {
		errs = append(errs, err)
	}
	if err := plan.CheckDecls(root, p.Creates, "choose another resource name (or --singular)"); err != nil {
		errs = append(errs, err)
	}

	spec, err := os.ReadFile(filepath.Join(root, SpecPath))
	if err != nil {
		return nil, err
	}
	snippet, err := render("openapi.yaml.tmpl", r)
	if err != nil {
		return nil, err
	}
	newSpec, changes, err := appendOpenAPI(spec, snippet)
	if err != nil {
		errs = append(errs, err)
	} else {
		p.Modifies = append(p.Modifies, plan.Modify{Path: SpecPath, Content: newSpec, Changes: changes})
	}

	mods, err := r.wire(root)
	if err != nil {
		errs = append(errs, err)
	}
	p.Modifies = append(p.Modifies, mods...)

	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("gen resource %s: nothing was written:\n%w", r.Plural, err)
	}
	return p, nil
}

// wire inserts the wiring lines at the markers (validating each marker and
// that no line is already present) and reformats the edited files.
func (r *Resource) wire(root string) ([]plan.Modify, error) {
	var errs []error
	byFile := map[string][]insertion{}
	var files []string
	for _, in := range r.wiring() {
		if _, ok := byFile[in.file]; !ok {
			files = append(files, in.file)
		}
		byFile[in.file] = append(byFile[in.file], in)
	}
	var mods []plan.Modify
	for _, file := range files {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var changes []string
		ok := true
		for _, in := range byFile[file] {
			out, err := gofile.Insert(file, src, in.marker, in.line)
			if err != nil {
				errs = append(errs, err)
				ok = false
				continue
			}
			src = out
			changes = append(changes, fmt.Sprintf("at gen:insert:%-17s %s", in.marker, in.line))
		}
		if !ok {
			continue
		}
		if file == AppPath {
			db := "pgDB"
			if r.Store == StoreDynamo {
				db = "dynamoDB"
			}
			if !regexp.MustCompile(`(?m)^\s*(\w+\s*,\s*)*` + db + `(\s*,\s*\w+)*\s*:?=`).Match(src) {
				errs = append(errs, fmt.Errorf("%s: no variable %s; the %s repositories are constructed from it (restore it above the gen:insert:app-repositories marker)", file, db, r.Store))
				continue
			}
		}
		// The inserted lines use these packages; a tree without any resource
		// may not import them yet.
		imports := []string{gofile.LocalPrefix + "/internal/service"}
		if file == AppPath {
			imports = append(imports, r.repositoryImport())
		}
		for _, imp := range imports {
			if src, err = gofile.AddImport(file, src, "", imp); err != nil {
				break
			}
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out, err := gofile.Format(file, src)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		mods = append(mods, plan.Modify{Path: file, Content: out, Changes: changes})
	}
	return mods, errors.Join(errs...)
}

var migrationRE = regexp.MustCompile(`^(\d{6})_([a-z0-9_]+)\.(up|down)\.sql$`)

// refIndex is the data of the migration that indexes a reference field.
type refIndex struct {
	R     *Resource
	Field Field
}

// nextMigration returns the next free migration version, or an error if a
// migration with one of the resource's names (the table, the indexes of
// its reference fields) already exists.
func nextMigration(root string, r *Resource) (int, error) {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(MigrationsDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	mine := []string{r.MigrationName()}
	for _, f := range r.RefFields() {
		mine = append(mine, r.RefIndexMigrationName(f))
	}
	highest := 0
	for _, e := range entries {
		m := migrationRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		if slices.Contains(mine, m[2]) {
			return 0, fmt.Errorf("%s/%s already exists: the table %s seems to exist already; choose another name", MigrationsDir, e.Name(), r.Plural)
		}
		n, _ := strconv.Atoi(m[1])
		highest = max(highest, n)
	}
	return highest + 1, nil
}

// resolveRefs finds the resource every reference field names (ref=rooms)
// among the tree's resources and fills in Field.Target. The referenced
// resource must exist, with what the generated code uses: its repository
// variable in internal/app/api.go and servicetest.<R>, the stored item
// the generated tests seed.
func resolveRefs(root string, r *Resource) error {
	if !r.HasRefs() {
		return nil
	}
	existing, err := owners.Existing(root)
	if err != nil {
		return err
	}
	app, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(AppPath)))
	if err != nil {
		return err
	}
	var errs []error
	for i, f := range r.Fields {
		if f.Ref == "" {
			continue
		}
		var plurals []string
		var found *owners.Resource
		for _, e := range existing {
			plurals = append(plurals, e.Plural)
			if e.Plural == f.Ref {
				found = &e
			}
		}
		if found == nil {
			hint := "generate it first (gen resource " + f.Ref + " --fields ...), then this one"
			for _, e := range existing {
				if e.Singular == f.Ref {
					hint = "name it by its plural, as gen resource does: ref=" + e.Plural
				}
			}
			slices.Sort(plurals)
			errs = append(errs, fmt.Errorf("--fields %s: ref=%s: there is no resource %s (existing: %s); %s", f.Name, f.Ref, f.Ref, strings.Join(plurals, ", "), hint))
			continue
		}
		t := &RefTarget{
			Plural: found.Plural, Singular: found.Singular, Go: found.Go,
			Lower: names.LowerGo(found.Singular), Human: names.Human(found.Singular),
			HumanPlural: names.Human(found.Plural), Var: names.LowerGo(found.Plural),
		}
		t.A = names.Article(t.Human)
		if !regexp.MustCompile(`(?m)^\s*` + t.Lower + `Repo\s*:=`).Match(app) {
			errs = append(errs, fmt.Errorf("--fields %s: ref=%s: %s has no variable %sRepo (the %s repository, passed to the new service); restore its line above gen:insert:app-repositories", f.Name, f.Ref, AppPath, t.Lower, t.Human))
		}
		seed := "internal/service/servicetest/" + t.Singular + ".go"
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(seed)))
		if err != nil || !regexp.MustCompile(`(?m)^func `+t.Go+`\(id uuid\.UUID, n int\) domain\.`+t.Go+` \{`).Match(src) {
			errs = append(errs, fmt.Errorf("--fields %s: ref=%s: %s has no func %s(id uuid.UUID, n int) domain.%s, with which the generated tests store the %s they reference (gen resource writes it for every resource; add it by hand for an older one, docs/agents/gen.md 「参照するフィールド」)", f.Name, f.Ref, seed, t.Go, t.Go, names.Human(t.Plural)))
		}
		r.Fields[i].Target = t
	}
	return errors.Join(errs...)
}

// checkNames refuses a resource whose name would take files away from
// another resource or from a job or cron: by the naming rule (docs/agents/extending.md
// 「名前の衝突」), a file <name>_<topic> belongs to the resource with the longest
// matching name, so resource loan_notices would take over loans'
// extension loan_notice_x.go (and collide with loan_notice.go), and
// resource job_postings would own gen job posting's
// internal/domain/job_posting.go.
func checkNames(root string, r *Resource) error {
	problems, err := owners.Captured(root, r.Singular, r.Plural, r.Files())
	if err != nil {
		return err
	}
	me := []owners.Resource{{Singular: r.Singular, Plural: r.Plural}}
	for _, kind := range []string{"job", "cron"} {
		handlers, err := filepath.Glob(filepath.Join(root, "internal", "handler", kind, "*.go"))
		if err != nil {
			return err
		}
		for _, h := range handlers {
			name := strings.TrimSuffix(filepath.Base(h), ".go")
			if strings.HasSuffix(name, "_test") {
				continue
			}
			if _, _, ok := owners.Owner(kind+"_"+name, me); ok {
				problems = append(problems, fmt.Sprintf("the %s %q has files named %s_%s (internal/app/%s_%s_test.go): by the naming rule they would belong to resource %s (docs/agents/extending.md 「名前の衝突」); choose another resource name", kind, name, kind, name, kind, name, r.Plural))
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	errs := make([]error, len(problems))
	for i, p := range problems {
		errs[i] = errors.New(p)
	}
	return errors.Join(errs...)
}
