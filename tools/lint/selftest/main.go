// Command selftest proves that every depguard layer rule in .golangci.yml
// actually fires, and that every path-scoped forbidigo rule fires inside
// its scope and only there.
//
//	go run ./tools/lint/selftest   (make lint-selftest)
//
// depguard matches `files` globs against absolute paths and silently skips
// a glob that matches nothing, so a typo in a glob would disable a rule
// without any error. The forbidigo rules are scoped by path regexps in
// `exclusions.rules`, with the same failure mode. This program copies the
// repository to a temporary directory, drops one violating file per case
// into it, runs golangci-lint (depguard and forbidigo only), and fails
// unless every expected violation is reported and no "must not fire" case
// is reported.
//
// When you add or change a depguard rule or a forbidigo scope, add cases
// here.
package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const module = "github.com/bankai-tensei/go-keyway"

// testCase drops a file that imports importPath into dir.
type testCase struct {
	// rule is the depguard rule name in .golangci.yml. depguard reports
	// each import once, under one matching rule, so where two rules both
	// deny an import the accepted names are separated by "|".
	rule       string
	dir        string // slash path relative to the repo root
	importPath string
	fire       bool // true: rule must report this file; false: NO rule may report it
	test       bool // write the file as a _test.go file
}

// Package directories are chosen so that the violating import cannot form
// an import cycle now or after the layers grow (a cycle would
// be a type-check error and hide the depguard result). New zzselftest*
// sub-packages are used where the layer itself is imported by the target.
var cases = []testCase{
	// handler (direct children of internal/handler: proves `**/x/**` matches x/a.go)
	{"handler", "internal/handler", module + "/internal/repository", true, false},
	{"handler", "internal/handler", module + "/internal/gen/pg", true, false},
	{"handler", "internal/handler", module + "/internal/gen/dynamo", true, false},
	{"handler", "internal/handler", "github.com/jackc/pgx/v5", true, false},
	{"handler", "internal/handler", "github.com/aws/aws-sdk-go-v2/aws", true, false},
	// handler rule also covers nested packages
	{"handler", "internal/handler/zzselftesthandler", module + "/internal/gen/pg", true, false},

	// job / cron handlers
	{"handler-job-cron", "internal/handler/job", "net/http", true, false},
	{"handler-job-cron", "internal/handler/job", module + "/internal/gen/api", true, false},
	{"handler-job-cron", "internal/handler/cron", "net/http", true, false},
	{"handler-job-cron", "internal/handler/cron", module + "/internal/gen/api", true, false},
	{"handler", "internal/handler/job", "github.com/jackc/pgx/v5", true, false},
	// ordinary HTTP handlers may use net/http
	{"handler-job-cron", "internal/handler/zzselftesthandler", "net/http", false, false},

	// service
	{"service", "internal/service/zzselftestservice", "net/http", true, false},
	{"service|lambda", "internal/service/zzselftestservice", "github.com/aws/aws-lambda-go/events", true, false},
	{"service", "internal/service/zzselftestservice", module + "/internal/gen/api", true, false},
	{"service", "internal/service/zzselftestservice", module + "/internal/gen/pg", true, false},
	{"service", "internal/service/zzselftestservice", module + "/internal/handler", true, false},
	{"service", "internal/service/zzselftestservice", "github.com/jackc/pgx/v5", true, false},
	{"service", "internal/service/zzselftestservice", "github.com/aws/aws-sdk-go-v2/aws", true, false},
	{"service", "internal/service/zzselftestservice", "net/http", true, true}, // tests too
	{"service-repository", "internal/service/zzselftestservice", module + "/internal/repository", true, false},
	{"service-repository", "internal/service/zzselftestservice", module + "/internal/repository/memory", true, false},
	{"service-repository", "internal/service", module + "/internal/repository/memory", true, false},
	// service TESTS may import the reference repository (memory), and nothing else under internal/repository
	{"service-test-repository", "internal/service", module + "/internal/repository/memory", false, true},
	{"service-test-repository", "internal/service/zzselftestservice", module + "/internal/repository/memory", false, true},
	{"service-test-repository", "internal/service", module + "/internal/repository/pg", true, true},
	{"service-test-repository", "internal/service/zzselftestservice", module + "/internal/repository/dynamo", true, true},
	{"service-test-repository", "internal/service/zzselftestservice", module + "/internal/repository", true, true},
	// ...and so may the test doubles in servicetest (non-test files), nothing else under internal/repository
	{"service-repository|service-test-repository", "internal/service/servicetest", module + "/internal/repository/memory", false, false},
	{"service-test-repository", "internal/service/servicetest", module + "/internal/repository/pg", true, false},
	{"service-test-repository", "internal/service/servicetest", module + "/internal/repository/dynamo", true, true},

	// test helpers (servicetest, pgtest) are imported by _test.go files only
	{"test-helpers", "internal/app", module + "/internal/service/servicetest", true, false},
	{"test-helpers", "internal/handler/zzselftesthandler", module + "/internal/service/servicetest", true, false},
	{"test-helpers", "internal/app", module + "/internal/platform/pgtest", true, false},
	{"test-helpers", "internal/repository/zzselftestrepo", module + "/internal/platform/pgtest", true, false},
	{"test-helpers", "internal/app", module + "/internal/service/servicetest", false, true},
	{"test-helpers", "internal/app", module + "/internal/platform/pgtest", false, true},
	{"test-helpers", "internal/repository/pg", module + "/internal/platform/pgtest", false, true},

	// handlers and services import no internal/platform package (empty allow-list)
	{"handler-service-platform", "internal/handler", module + "/internal/platform/httpmw", true, false},
	{"handler-service-platform", "internal/handler/job", module + "/internal/platform/jobqueue", true, false},
	{"handler-service-platform", "internal/handler/cron", module + "/internal/platform/logger", true, false},
	{"handler-service-platform", "internal/service/zzselftestservice", module + "/internal/platform/pgretry", true, false},
	{"handler-service-platform", "internal/service/zzselftestservice", module + "/internal/platform/config", true, true}, // tests too
	// the rule is about internal/platform only: other imports of a service stay allowed
	{"handler-service-platform", "internal/service/zzselftestservice", module + "/internal/domain", false, false},
	// ...and other layers may still import platform
	{"handler-service-platform", "internal/repository/zzselftestrepo", module + "/internal/platform/pgretry", false, false},

	// repository
	{"repository", "internal/repository/zzselftestrepo", module + "/internal/service", true, false},
	{"repository", "internal/repository/zzselftestrepo", module + "/internal/handler", true, false},
	{"repository", "internal/repository/zzselftestrepo", module + "/internal/app", true, false},
	{"repository", "internal/repository/zzselftestrepo", "net/http", true, false},
	// repositories may use storage packages
	{"repository", "internal/repository/zzselftestrepo", "github.com/jackc/pgx/v5", false, false},

	// platform
	{"platform", "internal/platform/zzselftestplatform", module + "/internal/handler", true, false},
	{"platform", "internal/platform/zzselftestplatform", module + "/internal/service", true, false},
	{"platform", "internal/platform/zzselftestplatform", module + "/internal/repository", true, false},
	{"platform", "internal/platform/zzselftestplatform", module + "/internal/app", true, false},
	{"platform", "internal/platform/zzselftestplatform", module + "/internal/apperr", true, false},

	// apperr
	{"apperr", "internal/apperr/zzselftestapperr", module + "/internal/repository", true, false},
	{"apperr", "internal/apperr/zzselftestapperr", module + "/internal/service", true, false},
	{"apperr", "internal/apperr/zzselftestapperr", module + "/internal/handler", true, false},
	{"apperr", "internal/apperr/zzselftestapperr", module + "/internal/gen/pg", true, false},
	{"apperr", "internal/apperr/zzselftestapperr", module + "/internal/gen/dynamo", true, false},

	// domain (allow-list)
	{"domain", "internal/domain", "gopkg.in/yaml.v3", true, false},
	{"domain", "internal/domain", module + "/internal/platform/logger", true, false},
	{"domain", "internal/domain", "github.com/google/uuid", false, false},
	{"domain", "internal/domain", "net/url", false, false},

	// cmd (allow-list)
	{"cmd", "cmd/zzselftestcmd", module + "/internal/handler", true, false},
	{"cmd", "cmd/zzselftestcmd", "gopkg.in/yaml.v3", true, false},
	{"cmd", "cmd/zzselftestcmd", module + "/internal/platform/logger", false, false},
	{"cmd", "cmd/zzselftestcmd", module + "/internal/app", false, false},

	// aws-lambda-go only in internal/platform/lambdahttp and internal/platform/lambdaevent
	{"lambda", "internal/app/zzselftestapp", "github.com/aws/aws-lambda-go/events", true, false},
	{"lambda", "internal/handler", "github.com/aws/aws-lambda-go/lambda", true, false},
	{"handler-job-cron|lambda", "internal/handler/job", "github.com/aws/aws-lambda-go/events", true, false},
	{"handler-job-cron|lambda", "internal/handler/cron", "github.com/aws/aws-lambda-go/events", true, false},
	{"cmd|lambda", "cmd/zzselftestcmd", "github.com/aws/aws-lambda-go/lambda", true, false},
	{"lambda", "internal/platform/zzselftestplatform", "github.com/aws/aws-lambda-go/events", true, false},
	{"lambda", "internal/platform/jobqueue", "github.com/aws/aws-lambda-go/events", true, false},
	{"lambda", "internal/platform/lambdaevent", "github.com/aws/aws-lambda-go/events", false, false},
	{"lambda", "internal/platform/lambdaevent", "github.com/aws/aws-lambda-go/lambdacontext", false, true},
	{"lambda", "internal/platform/lambdahttp", "github.com/aws/aws-lambda-go/lambda", false, false},
	{"lambda", "internal/platform/httpmw", "github.com/aws/aws-lambda-go/events", true, false},
	{"lambda", "internal/platform/httpmw", "github.com/aws/aws-lambda-go/events", false, true}, // its tests build API Gateway events
	// cmd/* may use the Lambda adapters (they are platform packages)
	{"cmd", "cmd/zzselftestcmd", module + "/internal/platform/lambdaevent", false, false},
	// job/cron handlers may use services and domain, like HTTP handlers
	{"handler|handler-job-cron", "internal/handler/job", module + "/internal/service", false, false},
	{"handler|handler-job-cron", "internal/handler/cron", module + "/internal/domain", false, false},

	// internal/app wires by hand: no reflection (its tests may compare with reflect)
	{"app", "internal/app", "reflect", true, false},
	{"app", "internal/app/zzselftestapp", "reflect", true, false},
	{"app", "internal/app", "reflect", false, true},
}

// srcCase drops a file with the given imports and function body into dir
// and expects forbidigo to report it with a message starting with msg
// (msg == "": forbidigo must NOT report it).
type srcCase struct {
	dir     string
	imports string // e.g. `"time"`; several separated by ";"
	body    string // statements of a function
	msg     string
	test    bool
}

// Message prefixes of the forbidigo rules in .golangci.yml.
const (
	msgClock   = "services take the time from the injected service.Clock"
	msgWait    = "services do not wait on the real clock"
	msgIDs     = "services create IDs with the injected service.IDGenerator"
	msgCtx     = "pass on the ctx you were given"
	msgProblem = "handlers return nil, err on failure"
	msgCursor  = "read the cursor with domain.ListParams.After"
	msgAWSCfg  = "the AWS SDK configuration is loaded once"
	msgFormat  = "register string formats per validator"
	msgEnv     = "read configuration in internal/platform/config only"
	msgPrint   = "use the *slog.Logger passed to you"
)

var srcCases = []srcCase{
	// Clock and IDGenerator: internal/service (tests too) and internal/handler (incl. job, cron).
	{"internal/service", `"time"`, "_ = time.Since(time.Time{})", msgClock, false},
	{"internal/service/zzselftestservice", `"time"`, "_ = time.Now()", msgClock, false},
	{"internal/service/zzselftestservice", `"time"`, "_ = time.Now()", msgClock, true},
	{"internal/service/zzselftestservice", `"github.com/google/uuid"`, "_, _ = uuid.NewV7()", msgIDs, false},
	{"internal/handler", `"github.com/google/uuid"`, "_ = uuid.NewString()", msgIDs, false},
	{"internal/handler/cron", `"time"`, "_ = time.Now()", msgClock, false},
	{"internal/handler/job", `"github.com/google/uuid"`, "_ = uuid.New()", msgIDs, false},
	{"internal/service/zzselftestservice", `"github.com/google/uuid"`, "_, _ = uuid.NewRandom()", msgIDs, true},
	{"internal/service/zzselftestservice", `"github.com/google/uuid"`, "_ = uuid.NewSHA1(uuid.Nil, nil)", "", true}, // deterministic: allowed
	{"tools/gen/internal/zzselftesttool", `"context"`, "_ = context.Background()", "", false},                       // not the application's internal/
	{"internal/platform/zzselftestplatform", `"time"`, "_ = time.Now()", "", false},
	{"internal/platform/zzselftestplatform", `tm "time"`, "_ = tm.Now()", "", false}, // aliased import
	{"internal/repository/zzselftestrepo", `"github.com/google/uuid"`, "_, _ = uuid.NewV7()", "", false},
	{"internal/app/zzselftestapp", `"time"`, "_ = time.Now()", "", false},

	// Timers and sleeps: internal/service only (tests too).
	{"internal/service", `"time"`, "time.Sleep(0)", msgWait, false},
	{"internal/service/zzselftestservice", `"time"`, "<-time.After(0)", msgWait, false},
	{"internal/service/zzselftestservice", `tm "time"`, "_ = tm.NewTicker(1)", msgWait, true},
	{"internal/service/zzselftestservice", `"time"`, "_ = time.NewTimer(0); _ = time.Tick(1)", msgWait, false},
	{"internal/service/zzselftestservice", `"time"`, "_ = time.AfterFunc(0, nil)", msgWait, false},
	{"internal/platform/zzselftestplatform", `"time"`, "time.Sleep(0)", "", false},
	{"internal/repository/zzselftestrepo", `"time"`, "<-time.After(0)", "", false},

	// Root contexts: nowhere in internal/ except tests.
	{"internal/service/zzselftestservice", `"context"`, "_ = context.Background()", msgCtx, false},
	{"internal/app/zzselftestapp", `"context"`, "_ = context.TODO()", msgCtx, false},
	{"internal/platform/zzselftestplatform", `"context"`, "_ = context.Background()", msgCtx, false},
	{"internal/repository/zzselftestrepo", `"context"`, "_ = context.Background()", msgCtx, false},
	{"internal/service/zzselftestservice", `"context"`, "_ = context.Background()", "", true},
	{"cmd/zzselftestcmd", `"context"`, "_ = context.Background()", "", false},

	// Error responses: never built in internal/handler.
	{"internal/handler", `"` + module + `/internal/gen/api"`, "_ = api.GetNote404ApplicationProblemPlusJSONResponse{}", msgProblem, false},
	{"internal/handler/zzselftesthandler", `"` + module + `/internal/gen/api"`, "_ = api.GetNote500ApplicationProblemPlusJSONResponse{}", msgProblem, false},
	{"internal/handler", `"` + module + `/internal/gen/api"`, "_ = api.GetNote200JSONResponse{}", "", false},
	{"internal/app/zzselftestapp", `"` + module + `/internal/gen/api"`, "_ = api.GetNote404ApplicationProblemPlusJSONResponse{}", "", false},

	// Cursors are read with ListParams.After, outside internal/domain.
	{"internal/repository/zzselftestrepo", `"` + module + `/internal/domain"`, `_, _ = domain.DecodeCursor("")`, msgCursor, false},
	{"internal/domain", ``, `_, _ = DecodeCursor("")`, "", false},

	// The AWS SDK configuration is loaded in internal/platform/awsclient only.
	{"internal/platform/zzselftestplatform", `awsconfig "github.com/aws/aws-sdk-go-v2/config"`, "_, _ = awsconfig.LoadDefaultConfig(nil)", msgAWSCfg, false},
	{"internal/platform/awsclient", `awsconfig "github.com/aws/aws-sdk-go-v2/config"`, "_, _ = awsconfig.LoadDefaultConfig(nil)", "", false},

	// No process-wide OpenAPI string formats, anywhere.
	{"internal/app/zzselftestapp", `"github.com/getkin/kin-openapi/openapi3"`, `openapi3.DefineStringFormat("x", ".*")`, msgFormat, false},

	// Pre-existing rules and their exclusions.
	{"internal/service/zzselftestservice", `"os"`, `_ = os.Getenv("X")`, msgEnv, false},
	{"internal/platform/config", `"os"`, `_ = os.Getenv("X")`, "", false},
	{"tools/gen/testgen", `"os"`, `_ = os.Environ()`, "", false},
	{"tools/gen/testgen", `"os"`, `_ = os.Getenv("X")`, msgEnv, false}, // the exception is os.Environ only
	{"tools/gen/zzselftesttool", `"os"`, `_ = os.Environ()`, msgEnv, false},
	{"internal/service/zzselftestservice", `"fmt"`, `fmt.Println()`, msgPrint, false},
	{"cmd/zzselftestcmd", `"fmt"`, `fmt.Println()`, "", false},
}

// stubModules are external modules a case imports that may not be in
// go.mod yet. They are replaced by empty local stubs in the copy only.
var stubModules = map[string]string{ // module path → package path to stub
	"github.com/jackc/pgx/v5":      "github.com/jackc/pgx/v5",
	"github.com/aws/aws-sdk-go-v2": "github.com/aws/aws-sdk-go-v2/aws",
}

// skipDirs are not copied.
var skipDirs = map[string]bool{".git": true, "dist": true, "infra": true, "node_modules": true}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "lint-selftest:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, ".golangci.yml")); err != nil {
		return errors.New("run from the repository root")
	}
	tmp, err := os.MkdirTemp("", "lint-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Resolve symlinks (macOS /var → /private/var) so reported paths match.
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return err
	}

	if err := copyTree(root, tmp); err != nil {
		return fmt.Errorf("copy repository: %w", err)
	}
	if err := addStubModules(ctx, tmp); err != nil {
		return err
	}
	files, err := writeCases(tmp)
	if err != nil {
		return err
	}
	srcFiles, err := writeSrcCases(tmp)
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "golangci-lint", "run", "--enable-only", "depguard,forbidigo", "./...")
	cmd.Dir = tmp
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	if runErr != nil && (!errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1) {
		return fmt.Errorf("golangci-lint: %w\n%s", runErr, out.String())
	}

	reported := parse(out.String())
	var failures []string
	for i, c := range cases {
		got, isReported := reported[files[i]]
		switch {
		case c.fire && !slices.Contains(strings.Split(c.rule, "|"), got):
			failures = append(failures, fmt.Sprintf("rule %q did NOT fire: %s imports %s (reported by: %q)", c.rule, c.dir, c.importPath, got))
		case !c.fire && isReported:
			failures = append(failures, fmt.Sprintf("import must be allowed but rule %q fired: %s imports %s", got, c.dir, c.importPath))
		}
	}
	forbidden := parseForbidigo(out.String())
	for i, c := range srcCases {
		got, isReported := forbidden[srcFiles[i]]
		switch {
		case c.msg != "" && !strings.HasPrefix(got, c.msg):
			failures = append(failures, fmt.Sprintf("forbidigo %q did NOT fire: %s: %s (reported: %q)", c.msg, srcFiles[i], c.body, got))
		case c.msg == "" && isReported:
			failures = append(failures, fmt.Sprintf("forbidigo must not fire but did: %s: %s (%q)", srcFiles[i], c.body, got))
		}
	}
	total := len(cases) + len(srcCases)
	if len(failures) > 0 {
		sort.Strings(failures)
		return fmt.Errorf("%d of %d cases failed:\n  %s\n\ngolangci-lint output:\n%s",
			len(failures), total, strings.Join(failures, "\n  "), out.String())
	}
	if strings.Contains(out.String(), "typecheck") {
		return fmt.Errorf("type-check errors in the copy (cases may be unreliable):\n%s", out.String())
	}
	if err := checkNolintGuard(ctx, tmp); err != nil {
		return err
	}
	fmt.Printf("lint-selftest: all %d depguard and %d forbidigo cases behave as expected; nolintguard rejects a //nolint:depguard\n", len(cases), len(srcCases))
	return nil
}

// checkNolintGuard proves that `make lint`'s nolintguard step fails on a
// //nolint naming depguard in the copy (its own tests cover the other
// forms), so the step cannot silently stop checking the repository.
func checkNolintGuard(ctx context.Context, tmp string) error {
	rel := "internal/handler/zz_selftest_nolint.go"
	src := "package handler\n\nimport _ \"net/http\" //nolint:depguard // selftest\n"
	if err := os.WriteFile(filepath.Join(tmp, filepath.FromSlash(rel)), []byte(src), 0o644); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "run", "./tools/lint/nolintguard", ".")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return fmt.Errorf("nolintguard accepted %s:\n%s", rel, out)
	case !errors.As(err, &exitErr) || exitErr.ExitCode() != 1:
		return fmt.Errorf("nolintguard: %w\n%s", err, out)
	case !strings.Contains(string(out), rel) || !strings.Contains(string(out), "depguard cannot be silenced"):
		return fmt.Errorf("nolintguard did not report %s:\n%s", rel, out)
	}
	return nil
}

var issueRE = regexp.MustCompile(`(?m)^(\S+\.go):\d+:\d+: import '[^']+' is not allowed from list '([^']+)'`)

// parse maps each reported file to the rule that reported it. Every case
// file has exactly one import, so there is at most one report per file.
func parse(out string) map[string]string {
	m := map[string]string{}
	for _, sm := range issueRE.FindAllStringSubmatch(out, -1) {
		m[filepath.ToSlash(sm[1])] = sm[2]
	}
	return m
}

var forbidigoRE = regexp.MustCompile(`(?m)^(\S+\.go):\d+:\d+: use of .* forbidden because "(.*)" \(forbidigo\)$`)

// parseForbidigo maps each file reported by forbidigo to the message of the
// (first) report. Every case file has exactly one forbidden use.
func parseForbidigo(out string) map[string]string {
	m := map[string]string{}
	for _, sm := range forbidigoRE.FindAllStringSubmatch(out, -1) {
		if _, dup := m[filepath.ToSlash(sm[1])]; !dup {
			m[filepath.ToSlash(sm[1])] = sm[2]
		}
	}
	return m
}

// writeSrcCases writes one file per srcCase and returns their relative paths.
func writeSrcCases(tmp string) ([]string, error) {
	files := make([]string, len(srcCases))
	for i, c := range srcCases {
		dir := filepath.Join(tmp, filepath.FromSlash(c.dir))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		pkg, err := packageName(dir)
		if err != nil {
			return nil, err
		}
		suffix := ".go"
		if c.test {
			suffix = "_test.go"
		}
		rel := fmt.Sprintf("%s/zz_selftest_src_%02d%s", c.dir, i, suffix)
		var src strings.Builder
		fmt.Fprintf(&src, "package %s\n\n", pkg)
		for imp := range strings.SplitSeq(c.imports, ";") {
			if imp != "" {
				fmt.Fprintf(&src, "import %s\n", imp)
			}
		}
		fmt.Fprintf(&src, "\nfunc zzSelftestSrc%02d() {\n\t%s\n}\n", i, c.body)
		if err := os.WriteFile(filepath.Join(tmp, filepath.FromSlash(rel)), []byte(src.String()), 0o644); err != nil {
			return nil, err
		}
		files[i] = rel
	}
	return files, nil
}

// writeCases writes one file per case and returns their relative paths.
func writeCases(tmp string) ([]string, error) {
	files := make([]string, len(cases))
	for i, c := range cases {
		dir := filepath.Join(tmp, filepath.FromSlash(c.dir))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		pkg, err := packageName(dir)
		if err != nil {
			return nil, err
		}
		suffix := ".go"
		if c.test {
			suffix = "_test.go"
		}
		rel := fmt.Sprintf("%s/zz_selftest_%02d%s", c.dir, i, suffix)
		src := fmt.Sprintf("package %s\n\nimport _ %q\n", pkg, c.importPath)
		if err := os.WriteFile(filepath.Join(tmp, filepath.FromSlash(rel)), []byte(src), 0o644); err != nil {
			return nil, err
		}
		files[i] = rel
		// Make sure the imported in-module package exists.
		if p, ok := strings.CutPrefix(c.importPath, module+"/"); ok {
			if err := ensurePackage(filepath.Join(tmp, filepath.FromSlash(p))); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

var packageRE = regexp.MustCompile(`(?m)^package (\w+)`)

// packageName returns the package name used by existing non-test files in
// dir, or a name derived from the directory (main under cmd/).
func packageName(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return "", err
		}
		if m := packageRE.FindSubmatch(b); m != nil {
			return string(m[1]), nil
		}
	}
	if strings.Contains(filepath.ToSlash(dir), "/cmd/") {
		return "main", nil
	}
	return filepath.Base(dir), nil
}

// ensurePackage creates an empty package in dir if it has no Go files.
func ensurePackage(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pkg, err := packageName(dir)
	if err != nil {
		return err
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	if len(matches) > 0 {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, "zz_selftest_stub.go"), []byte("package "+pkg+"\n"), 0o644)
}

// addStubModules replaces external modules missing from go.mod with empty
// local modules so the violating files type-check offline.
func addStubModules(ctx context.Context, tmp string) error {
	gomod, err := os.ReadFile(filepath.Join(tmp, "go.mod"))
	if err != nil {
		return err
	}
	for mod, pkg := range stubModules {
		if requires(gomod, mod) {
			continue
		}
		stubDir := filepath.Join(tmp, "zz_selftest_stubs", filepath.FromSlash(mod))
		pkgDir := filepath.Join(stubDir, filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(pkg, mod), "/")))
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stubDir, "go.mod"), []byte("module "+mod+"\n\ngo 1.27\n"), 0o644); err != nil {
			return err
		}
		name := filepath.Base(pkg)
		if strings.HasPrefix(name, "v") && strings.Trim(name[1:], "0123456789") == "" {
			name = filepath.Base(filepath.Dir(pkg)) // github.com/jackc/pgx/v5 → pgx
		}
		name = strings.NewReplacer("-", "", ".", "").Replace(name)
		if err := os.WriteFile(filepath.Join(pkgDir, "stub.go"), []byte("package "+name+"\n"), 0o644); err != nil {
			return err
		}
		rel, _ := filepath.Rel(tmp, stubDir)
		version := "v0.0.0"
		if strings.HasSuffix(mod, "/v5") {
			version = "v5.0.0"
		}
		edit := exec.CommandContext(ctx, "go", "mod", "edit",
			"-require="+mod+"@"+version,
			"-replace="+mod+"=./"+filepath.ToSlash(rel))
		edit.Dir = tmp
		if b, err := edit.CombinedOutput(); err != nil {
			return fmt.Errorf("go mod edit: %w\n%s", err, b)
		}
	}
	return nil
}

func requires(gomod []byte, mod string) bool {
	sc := bufio.NewScanner(bytes.NewReader(gomod))
	for sc.Scan() {
		f := strings.Fields(strings.TrimPrefix(strings.TrimSpace(sc.Text()), "require "))
		if len(f) >= 2 && f[0] == mod {
			return true
		}
	}
	return false
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(path, filepath.Join(dst, rel))
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
