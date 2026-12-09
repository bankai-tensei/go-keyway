package config

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Dynamo configures DynamoDB access (internal/platform/awsclient.NewDynamo).
// Entrypoints that use DynamoDB embed it in their config struct, filled by
// e.dynamo().
//
// Where requests go is decided explicitly, never by guessing from
// credentials:
//
//   - In Lambda (AWS_LAMBDA_RUNTIME_API is set): always AWS. DYNAMO_ENDPOINT
//     must be unset or "aws", and TABLE_PREFIX is required.
//   - Elsewhere: DynamoDB Local at DYNAMO_ENDPOINT, by default
//     http://localhost:${DYNAMO_PORT:-8000} (the compose service), with
//     fixed dummy credentials, so a local run can never use your real AWS
//     credentials. To reach real AWS from a laptop (e.g. contract tests
//     against a deployed stage) set DYNAMO_ENDPOINT=aws AND TABLE_PREFIX.
type Dynamo struct {
	// TablePrefix is TABLE_PREFIX. A table's physical name is
	// "<TablePrefix>-<logical name>"; infra/ names tables the same way
	// ("go-keyway-<stage>-<table>"), so adding a table adds no setting.
	// Default "go-keyway-local" locally; required on AWS.
	TablePrefix string
	// Endpoint is the DynamoDB Local base URL, or "" for AWS.
	Endpoint string
}

// Local reports whether the client talks to DynamoDB Local.
func (d Dynamo) Local() bool { return d.Endpoint != "" }

// DynamoAWS is the DYNAMO_ENDPOINT value that selects real AWS outside
// Lambda.
const DynamoAWS = "aws"

// DefaultTablePrefix is TABLE_PREFIX when running locally.
const DefaultTablePrefix = "go-keyway-local"

// DynamoDB table names allow [A-Za-z0-9_.-], 3–255 characters; the prefix
// leaves room for "-<logical name>".
var tablePrefixPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,200}$`)

func (e *env) dynamo() Dynamo {
	_, inLambda := e.raw("AWS_LAMBDA_RUNTIME_API")
	endpoint, endpointSet := e.raw("DYNAMO_ENDPOINT")
	prefix, prefixSet := e.raw("TABLE_PREFIX")

	var d Dynamo
	switch {
	case endpoint == DynamoAWS:
	case inLambda && endpointSet:
		e.fail("DYNAMO_ENDPOINT", "%q is set in Lambda; Lambda always uses AWS (unset it or use %q)", endpoint, DynamoAWS)
	case inLambda:
	case endpointSet:
		d.Endpoint = e.localEndpoint("DYNAMO_ENDPOINT", endpoint)
	default:
		port := e.intRange("DYNAMO_PORT", 8000, 1, 65535)
		d.Endpoint = fmt.Sprintf("http://localhost:%d", port)
	}

	switch {
	case prefixSet && !tablePrefixPattern.MatchString(prefix):
		e.fail("TABLE_PREFIX", "%q must match %s", prefix, tablePrefixPattern)
	case prefixSet:
		d.TablePrefix = prefix
	case d.Local():
		d.TablePrefix = DefaultTablePrefix
	default:
		e.fail("TABLE_PREFIX", "is required when using AWS (e.g. go-keyway-dev for stage dev)")
	}
	return d
}

// localEndpoint validates a DynamoDB Local URL. An AWS endpoint is
// rejected: local mode uses dummy credentials, and reaching AWS must be
// explicit (DYNAMO_ENDPOINT=aws).
func (e *env) localEndpoint(key, v string) string {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		e.fail(key, "%q must be %q or a DynamoDB Local base URL like http://localhost:8000", v, DynamoAWS)
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn") {
		e.fail(key, "%q is an AWS endpoint; set DYNAMO_ENDPOINT=%s to use AWS", v, DynamoAWS)
		return ""
	}
	return strings.TrimSuffix(v, "/")
}

// DynamoTest is the configuration of the DynamoDB contract tests
// (internal/repository/dynamo, `make test-contract`). Against DynamoDB
// Local, TablePrefix is "<TABLE_PREFIX>-contracttest_<project>" (project
// as in PostgresTest), so the tests never touch the tables `make dev` uses
// nor another checkout's. Against AWS (DYNAMO_ENDPOINT=aws) it is
// TABLE_PREFIX itself: the tests DELETE EVERY ITEM of that stage's tables.
type DynamoTest struct {
	Dynamo
	// ListSettle is how long list assertions are retried, because lists
	// read eventually consistent GSIs (DYNAMO_TEST_LIST_SETTLE, a Go
	// duration). Default 0 for DynamoDB Local, whose GSIs are updated
	// synchronously, and 10s on AWS.
	ListSettle time.Duration
}

// ContractTestTableSuffix is appended to TABLE_PREFIX, before the project
// suffix, to name the contract-test tables in DynamoDB Local.
const ContractTestTableSuffix = "-contracttest"

// LoadDynamoTest reads DynamoTest from the process environment and the
// checkout's .env (dotenv.go).
func LoadDynamoTest() (DynamoTest, error) {
	lookup, local, err := processEnv()
	if err != nil {
		return DynamoTest{}, err
	}
	return loadDynamoTest(lookup, local.defaultProject())
}

// loadDynamoTest reads DynamoTest; defaultProject is the compose project
// when COMPOSE_PROJECT_NAME is unset.
func loadDynamoTest(lookup LookupFunc, defaultProject string) (DynamoTest, error) {
	e := env{lookup: lookup}
	cfg := DynamoTest{Dynamo: e.dynamo()}
	cfg.ListSettle = 10 * time.Second
	if cfg.Local() {
		cfg.ListSettle = 0
		base := cfg.TablePrefix + ContractTestTableSuffix
		cfg.TablePrefix = base + projectSuffix(e.str("COMPOSE_PROJECT_NAME", defaultProject), 200-len(base))
	}
	if v, ok := e.raw("DYNAMO_TEST_LIST_SETTLE"); ok {
		d, err := time.ParseDuration(v)
		switch {
		case err != nil:
			e.fail("DYNAMO_TEST_LIST_SETTLE", "%q is not a duration (e.g. 5s)", v)
		case d < 0:
			e.fail("DYNAMO_TEST_LIST_SETTLE", "%s is negative", v)
		default:
			cfg.ListSettle = d
		}
	}
	return cfg, e.err()
}
