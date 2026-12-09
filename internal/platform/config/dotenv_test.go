package config

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDotenv(t *testing.T) {
	got, err := parseDotenv([]byte(`# comment
COMPOSE_PROJECT_NAME=keyway-wt2

export PG_PORT = 25432
DYNAMO_PORT=28000 # inline comment
API_PORT="28080"
LOG_LEVEL='debug' # quoted, then a comment
EMPTY=
HASH=a#b
# DATABASE_URL=postgres://ignored
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"COMPOSE_PROJECT_NAME": "keyway-wt2",
		"PG_PORT":              "25432",
		"DYNAMO_PORT":          "28000",
		"API_PORT":             "28080",
		"LOG_LEVEL":            "debug",
		"EMPTY":                "",
		"HASH":                 "a#b",
	}
	if !maps.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if _, err := parseDotenv([]byte("PG_PORT 5432\n")); err == nil || !strings.Contains(err.Error(), "line 1: want KEY=VALUE") {
		t.Errorf("malformed line: err = %v", err)
	}
}

func TestGoModModule(t *testing.T) {
	for mod, want := range map[string]string{
		"module github.com/x/y\n\ngo 1.26\n":     "github.com/x/y",
		"// c\nmodule \"github.com/x/y\" // c\n": "github.com/x/y",
		"go 1.26\n":                              "",
		"modulefoo bar\n":                        "",
	} {
		if got := goModModule([]byte(mod)); got != want {
			t.Errorf("goModModule(%q) = %q, want %q", mod, got, want)
		}
	}
	mod, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := modulePath(), goModModule(mod); got != want || got == "" {
		t.Errorf("modulePath() = %q, want %q (the module in the repository's go.mod)", got, want)
	}
}

// checkout lays out a fake checkout: root/go.mod (module mod), root/.env
// (dotenv, unless empty) and root/internal/pkg, and returns root.
func checkout(t *testing.T, mod, dotenv string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "My-App")
	if err := os.MkdirAll(filepath.Join(root, "internal", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+mod+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dotenv != "" {
		if err := os.WriteFile(filepath.Join(root, ".env"), []byte(dotenv), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestFindLocalEnv(t *testing.T) {
	const mod = "example.com/app"
	t.Run("from a package directory to the root's .env", func(t *testing.T) {
		root := checkout(t, mod, "PG_PORT=25432\n")
		l, err := findLocalEnv(filepath.Join(root, "internal", "pkg"), mod, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		if l.Root != root || l.File != filepath.Join(root, ".env") || l.Vars["PG_PORT"] != "25432" {
			t.Errorf("got %+v", l)
		}
		if got := l.defaultProject(); got != "my-app" {
			t.Errorf("defaultProject() = %q, want my-app (compose's normalization of the directory name)", got)
		}
	})
	t.Run("no .env: the root, nothing read", func(t *testing.T) {
		root := checkout(t, mod, "")
		l, err := findLocalEnv(root, mod, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		if l.Root != root || l.File != "" || l.Vars != nil {
			t.Errorf("got %+v", l)
		}
	})
	t.Run("a go.mod of another module is skipped", func(t *testing.T) {
		root := checkout(t, mod, "PG_PORT=25432\n")
		nested := filepath.Join(root, "infra")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "go.mod"), []byte("module example.com/app/infra\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		l, err := findLocalEnv(nested, mod, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		if l.Root != root {
			t.Errorf("Root = %q, want %q", l.Root, root)
		}
	})
	t.Run("outside any checkout of the module", func(t *testing.T) {
		root := checkout(t, "example.com/other", "PG_PORT=25432\n")
		l, err := findLocalEnv(root, mod, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		if l.Root != "" || l.Vars != nil {
			t.Errorf("got %+v, want nothing (another module's .env is not this app's)", l)
		}
	})
	t.Run("a malformed .env is an error", func(t *testing.T) {
		root := checkout(t, mod, "oops\n")
		if _, err := findLocalEnv(root, mod, os.ReadFile); err == nil || !strings.Contains(err.Error(), ".env: line 1") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("an unreadable .env is an error", func(t *testing.T) {
		root := checkout(t, mod, "")
		read := func(name string) ([]byte, error) {
			if filepath.Base(name) == ".env" {
				return nil, fs.ErrPermission
			}
			return os.ReadFile(name)
		}
		if _, err := findLocalEnv(root, mod, read); err == nil || !strings.Contains(err.Error(), "read "+filepath.Join(root, ".env")) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestLocalEnvLookup(t *testing.T) {
	l := localEnv{Root: "/w", File: "/w/.env", Vars: map[string]string{
		"COMPOSE_PROJECT_NAME": "keyway-wt2", "PG_PORT": "25432", "LOG_LEVEL": "debug",
	}}

	t.Run("plain go test: .env fills the unset variables", func(t *testing.T) {
		lookup, err := l.lookup(mapLookup(map[string]string{"LOG_LEVEL": "warn", "PG_PORT": ""}))
		if err != nil {
			t.Fatal(err)
		}
		for k, want := range map[string]string{"PG_PORT": "25432", "COMPOSE_PROJECT_NAME": "keyway-wt2", "LOG_LEVEL": "warn"} {
			if got, _ := lookup(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		if _, ok := lookup("DYNAMO_PORT"); ok {
			t.Error("DYNAMO_PORT is set, want unset (neither the environment nor .env sets it)")
		}
		cfg, err := loadPostgresTest(lookup, l.defaultProject())
		if err != nil {
			t.Fatal(err)
		}
		if cfg.URL != "postgres://app:app@localhost:25432/app_contracttest_keyway_wt2?sslmode=disable" {
			t.Errorf("URL = %q, want this checkout's port and test database", cfg.URL)
		}
	})

	t.Run("under make: equal values", func(t *testing.T) {
		if _, err := l.lookup(mapLookup(map[string]string{"COMPOSE_PROJECT_NAME": "keyway-wt2", "PG_PORT": "25432"})); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an empty value in .env means the default and does not conflict", func(t *testing.T) {
		l := localEnv{File: "/w/.env", Vars: map[string]string{"DATABASE_URL": ""}}
		lookup, err := l.lookup(mapLookup(map[string]string{"DATABASE_URL": "postgres://u@neon/db"}))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := lookup("DATABASE_URL"); got != "postgres://u@neon/db" {
			t.Errorf("DATABASE_URL = %q, want the environment's", got)
		}
	})

	t.Run("another checkout's .env exported in this shell", func(t *testing.T) {
		_, err := l.lookup(mapLookup(map[string]string{"COMPOSE_PROJECT_NAME": "go-keyway", "PG_PORT": "5432", "LOG_LEVEL": "info"}))
		if err == nil {
			t.Fatal("want an error")
		}
		for _, s := range []string{
			`PG_PORT is "5432" in the environment but "25432" in /w/.env`,
			`COMPOSE_PROJECT_NAME is "go-keyway" in the environment but "keyway-wt2"`,
			"unset PG_PORT",
		} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("error %q does not contain %q", err, s)
			}
		}
		if strings.Contains(err.Error(), "LOG_LEVEL") {
			t.Errorf("error %q names LOG_LEVEL, which may be overridden", err)
		}
	})
}

func TestProjectSuffix(t *testing.T) {
	for _, tt := range []struct {
		project string
		max     int
		want    string
	}{
		{"", 40, ""},
		{"keyway-wt2", 40, "_keyway_wt2"},
		{"My.App", 40, "_my_app"},
		{"keyway-wt2", 11, ""},
	} {
		if got := projectSuffix(tt.project, tt.max); got != tt.want {
			t.Errorf("projectSuffix(%q, %d) = %q, want %q", tt.project, tt.max, got, tt.want)
		}
	}
	long := projectSuffix(strings.Repeat("x", 100), 30)
	if len(long) != 30 || !strings.HasPrefix(long, "_xxxx") {
		t.Errorf("long suffix = %q (%d bytes), want 30 bytes", long, len(long))
	}
	if projectSuffix(strings.Repeat("x", 100), 30) == projectSuffix(strings.Repeat("x", 101), 30) {
		t.Error("two long names that share a prefix got the same suffix")
	}
}
