package names

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// These tests run the real oapi-codegen and sqlc (pinned in
// tools/tools.mod) on awkward names and check that the Go names they
// generate are exactly Go(name) / SQLCModel(table). Hand-written and
// generated code assign between api.*, pggen.* and domain.* field by field,
// so any disagreement would make generated resources fail to compile.

// awkwardFields are property / column names whose spelling is easy to get
// wrong.
var awkwardFields = []string{
	"url", "user_id", "ip", "api_key", "id_token", "ids", "http_url", "owner_uuid",
	"utf8_name", "v2_count", "ip4_addr", "db_name", "ts", "created_ts", "json_body",
	"guid", "user_ip_ttl", "acl_list", "xml_http", "title", "read_at",
}

// awkwardTables are plural resource names: their singular feeds operationIds
// and schema names (oapi-codegen) and model names (sqlc).
var awkwardTables = []string{
	"notes", "bookmarks", "widgets", "user_profiles", "categories", "addresses",
	"statuses", "boxes", "api_keys", "people", "url_ids", "ip_addresses", "news",
	"metadata", "campus", "http_logs", "xml_documents",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "tools.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repository root (tools/tools.mod) not found")
		}
		dir = parent
	}
}

func runTool(t *testing.T, root string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", append([]string{"tool", "-modfile=" + filepath.Join(root, "tools", "tools.mod")}, args...)...)
	cmd.Dir = root // go tool -modfile needs the main module
	cmd.Env = append(cmd.Environ(), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out.String())
	}
}

// goDecls returns the type names in a Go file and, per struct type, its
// field names.
func goDecls(t *testing.T, file string) (types map[string]bool, fields map[string][]string) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	types, fields = map[string]bool{}, map[string][]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		types[ts.Name.Name] = true
		if st, ok := ts.Type.(*ast.StructType); ok {
			for _, fl := range st.Fields.List {
				for _, nm := range fl.Names {
					fields[ts.Name.Name] = append(fields[ts.Name.Name], nm.Name)
				}
			}
		}
		return true
	})
	return types, fields
}

func TestOAPICodegenAgrees(t *testing.T) {
	if testing.Short() {
		t.Skip("runs oapi-codegen")
	}
	root := repoRoot(t)
	dir := t.TempDir()

	// The real config, with the output redirected.
	var cfg map[string]any
	raw, err := os.ReadFile(filepath.Join(root, "oapi-codegen.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["output"] = filepath.Join(dir, "out.go")
	cfg["package"] = "out"
	raw, err = yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cfg.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var spec strings.Builder
	spec.WriteString("openapi: 3.0.3\ninfo: {title: t, version: \"1\"}\npaths:\n")
	for i, table := range awkwardTables {
		one := singularOrSelf(table)
		fmt.Fprintf(&spec, "  /p%d:\n    get:\n      operationId: get%s\n      responses:\n        \"200\":\n          description: ok\n          content:\n            application/json:\n              schema:\n                $ref: \"#/components/schemas/%sList\"\n", i, Go(one), Go(one))
	}
	spec.WriteString("components:\n  schemas:\n    Thing:\n      type: object\n      properties:\n")
	for _, f := range awkwardFields {
		fmt.Fprintf(&spec, "        %s:\n          type: string\n", f)
	}
	for _, table := range awkwardTables {
		fmt.Fprintf(&spec, "    %sList:\n      type: object\n      properties:\n        next_cursor:\n          type: string\n", Go(singularOrSelf(table)))
	}
	if err := os.WriteFile(filepath.Join(dir, "spec.yaml"), []byte(spec.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, root, nil, "oapi-codegen", "-config", filepath.Join(dir, "cfg.yaml"), filepath.Join(dir, "spec.yaml"))

	types, fields := goDecls(t, filepath.Join(dir, "out.go"))
	var want []string
	for _, f := range awkwardFields {
		want = append(want, Go(f))
	}
	got := fields["Thing"] // oapi-codegen sorts properties by name
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("oapi-codegen property names:\n got  %v\n want %v", got, want)
	}
	for _, table := range awkwardTables {
		one := Go(singularOrSelf(table))
		for _, typ := range []string{one + "List", "Get" + one + "RequestObject", "Get" + one + "200JSONResponse"} {
			if !types[typ] {
				t.Errorf("oapi-codegen did not generate type %s (operationId get%s)", typ, one)
			}
		}
	}
}

func TestSQLCAgrees(t *testing.T) {
	if testing.Short() {
		t.Skip("runs sqlc")
	}
	root := repoRoot(t)
	dir := t.TempDir()

	// The real config, with the paths redirected.
	var cfg map[string]any
	raw, err := os.ReadFile(filepath.Join(root, "sqlc.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	sql := cfg["sql"].([]any)[0].(map[string]any)
	sql["schema"], sql["queries"] = "schema", "queries"
	goCfg := sql["gen"].(map[string]any)["go"].(map[string]any)
	goCfg["out"] = "out"
	var inits []string
	for _, v := range goCfg["initialisms"].([]any) {
		inits = append(inits, v.(string))
	}
	if !slices.Equal(inits, Initialisms()) {
		t.Errorf("sqlc.yaml initialisms = %v\nwant names.Initialisms() = %v", inits, Initialisms())
	}
	raw, err = yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"schema", "queries"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "sqlc.yaml"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	var schema, queries strings.Builder
	for _, table := range awkwardTables {
		fmt.Fprintf(&schema, "CREATE TABLE %s (\n    id uuid PRIMARY KEY", table)
		for _, f := range awkwardFields {
			fmt.Fprintf(&schema, ",\n    %s text NOT NULL", f)
		}
		schema.WriteString("\n);\n")
		fmt.Fprintf(&queries, "-- name: Get%s :one\nSELECT id, %s FROM %s WHERE id = @id;\n\n", Go(table), strings.Join(awkwardFields, ", "), table)
	}
	if err := os.WriteFile(filepath.Join(dir, "schema", "1.up.sql"), []byte(schema.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "queries", "q.sql"), []byte(queries.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	runTool(t, root, []string{"CGO_ENABLED=0"}, "sqlc", "generate", "-f", filepath.Join(dir, "sqlc.yaml"))

	_, fields := goDecls(t, filepath.Join(dir, "out", "models.go"))
	want := []string{"ID"}
	for _, f := range awkwardFields {
		want = append(want, Go(f))
	}
	for _, table := range awkwardTables {
		model := SQLCModel(table)
		got, ok := fields[model]
		if !ok {
			t.Errorf("sqlc did not generate model %s for table %s (models: %v)", model, table, keys(fields))
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("sqlc model %s fields:\n got  %v\n want %v", model, got, want)
		}
		if one, ok := Singular(table); ok && Go(one) != model {
			t.Errorf("table %s: derived singular %s (Go %s) disagrees with sqlc model %s", table, one, Go(one), model)
		}
	}
}

func singularOrSelf(table string) string {
	if one, ok := Singular(table); ok {
		return one
	}
	return table + "_item"
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
