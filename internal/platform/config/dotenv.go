package config

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// The checkout's .env (docs/agents/runtime.md 「.env の読み方」).
//
// `make` includes and exports the repository-root .env, but a plain
// `go test` or `go run ./cmd/...` does not, and the defaults (PG_PORT 5432,
// DYNAMO_PORT 8000) are the ports of whichever checkout's compose happens
// to listen there. So every Load* function, outside Lambda, also reads the
// .env of the checkout it runs in:
//
//   - The checkout is found from the working directory (go test runs in the
//     package directory, go run where it is typed): the nearest directory
//     upwards whose go.mod declares this module. No such directory, or no
//     .env in it, means nothing is read (CI has no .env).
//   - A variable set (non-empty) in the process environment wins; .env fills
//     in the rest. Under make the two are always equal (make exports .env).
//   - The variables that choose a database, a table set or a compose project
//     (localIdentityKeys) must not disagree: set in both with different
//     values is an error naming both. The usual cause is another checkout's
//     .env exported in this shell, which would connect to that checkout's
//     database.
//
// The format is the subset make and docker compose read alike: KEY=VALUE
// lines, blank lines and # comments, an optional "export " prefix, a value
// optionally wrapped in matching quotes, and " #" starting a comment after
// an unquoted value.

// EnvFile is the name of the per-checkout settings file.
const EnvFile = ".env"

// localIdentityKeys select which database, DynamoDB tables or compose
// project a local run uses. The process environment and .env must agree on
// each of them.
var localIdentityKeys = []string{
	"COMPOSE_PROJECT_NAME", "PG_PORT", "DYNAMO_PORT",
	"DB_DIALECT", "DATABASE_URL", "DATABASE_MIGRATE_URL", "DSQL_ENDPOINT",
	"DYNAMO_ENDPOINT", "TABLE_PREFIX",
}

// localEnv is the checkout a process runs in, and its .env.
type localEnv struct {
	// Root is the checkout's root directory (where go.mod declares this
	// module), or "" when the process does not run inside one.
	Root string
	// File is the path of Root's .env, or "" when there is none.
	File string
	// Vars are the variables File sets.
	Vars map[string]string
}

// defaultProject is docker compose's default project name for the
// checkout: the root directory's base name, lowercased, keeping only
// [a-z0-9_-]. "" when there is no checkout.
func (l localEnv) defaultProject() string {
	if l.Root == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(filepath.Base(l.Root)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// lookup returns a LookupFunc that reads base (the process environment)
// first and Vars for the variables base leaves unset or empty. It fails if
// base and Vars disagree on a localIdentityKeys variable.
func (l localEnv) lookup(base LookupFunc) (LookupFunc, error) {
	var errs []error
	for _, k := range localIdentityKeys {
		fileV, inFile := l.Vars[k]
		procV, inProc := base(k)
		procV = unquote(strings.TrimSpace(procV))
		if !inFile || !inProc || procV == "" || fileV == "" || procV == fileV {
			continue
		}
		errs = append(errs, fmt.Errorf("config: %s is %q in the environment but %q in %s. "+
			"Local runs read this checkout's %s (make exports it), so the environment must not disagree with it: "+
			"a different value usually comes from another checkout's %s exported in this shell and would use that checkout's database. "+
			"Unset it (unset %s) or change %s", k, procV, fileV, l.File, EnvFile, EnvFile, k, l.File))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return func(k string) (string, bool) {
		if v, ok := base(k); ok && strings.TrimSpace(v) != "" {
			return v, true
		}
		v, ok := l.Vars[k]
		return v, ok
	}, nil
}

// processEnv returns the lookup every Load* function uses: the process
// environment, completed by the checkout's .env outside Lambda.
func processEnv() (LookupFunc, localEnv, error) {
	if v, ok := os.LookupEnv("AWS_LAMBDA_RUNTIME_API"); ok && v != "" {
		return os.LookupEnv, localEnv{}, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, localEnv{}, fmt.Errorf("config: find the checkout's %s: %w", EnvFile, err)
	}
	l, err := findLocalEnv(wd, modulePath(), os.ReadFile)
	if err != nil {
		return nil, l, err
	}
	lookup, err := l.lookup(os.LookupEnv)
	return lookup, l, err
}

// findLocalEnv walks up from dir to the nearest directory whose go.mod
// declares module, and reads its .env if there is one.
func findLocalEnv(dir, module string, readFile func(string) ([]byte, error)) (localEnv, error) {
	for {
		if mod, err := readFile(filepath.Join(dir, "go.mod")); err == nil && goModModule(mod) == module {
			l := localEnv{Root: dir}
			file := filepath.Join(dir, EnvFile)
			body, err := readFile(file)
			if errors.Is(err, fs.ErrNotExist) {
				return l, nil
			}
			if err != nil {
				return l, fmt.Errorf("config: read %s: %w", file, err)
			}
			vars, err := parseDotenv(body)
			if err != nil {
				return l, fmt.Errorf("config: %s: %w", file, err)
			}
			l.File, l.Vars = file, vars
			return l, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return localEnv{}, nil
		}
		dir = parent
	}
}

// modulePath is the path of the module this package belongs to (it follows
// a rename of the module, unlike a constant).
func modulePath() string {
	return strings.TrimSuffix(reflect.TypeFor[localEnv]().PkgPath(), "/internal/platform/config")
}

// goModModule returns the module path declared by a go.mod, or "".
func goModModule(mod []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(mod))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "module"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			if i := strings.Index(rest, "//"); i >= 0 {
				rest = rest[:i]
			}
			return unquote(strings.TrimSpace(rest))
		}
	}
	return ""
}

// parseDotenv parses the .env format described at the top of this file.
func parseDotenv(body []byte) (map[string]string, error) {
	vars := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(body))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("line %d: want KEY=VALUE, got %q", n, sc.Text())
		}
		value = strings.TrimSpace(value)
		if q := quoted(value); q != "" {
			value = q[1 : len(q)-1]
		} else if i := strings.Index(value, " #"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		vars[key] = value
	}
	return vars, sc.Err()
}

// quoted returns the leading quoted part of v ('…' or "…") when it is the
// whole value or is followed by a comment, else "".
func quoted(v string) string {
	if len(v) < 2 || (v[0] != '"' && v[0] != '\'') {
		return ""
	}
	end := strings.IndexByte(v[1:], v[0])
	if end < 0 {
		return ""
	}
	q, rest := v[:end+2], strings.TrimSpace(v[end+2:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return ""
	}
	return q
}

func unquote(v string) string {
	if q := quoted(v); q != "" && len(q) == len(v) {
		return q[1 : len(q)-1]
	}
	return v
}

// projectSuffix turns a compose project name into a suffix for the
// contract-test database and DynamoDB tables: "_" + the name with every
// character outside [a-z0-9_] replaced by "_", or "" for no project. Names
// longer than max are shortened and made unique with a hash.
func projectSuffix(project string, maxLen int) string {
	if project == "" || maxLen < 12 {
		return "" // no project, or no room left in the name for one
	}
	b := []byte(strings.ToLower(project))
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			b[i] = '_'
		}
	}
	s := "_" + string(b)
	if len(s) > maxLen {
		sum := sha256.Sum256([]byte(project))
		h := "_" + hex.EncodeToString(sum[:4])
		s = s[:maxLen-len(h)] + h
	}
	return s
}
