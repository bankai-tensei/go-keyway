package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/assertions"
	"github.com/aws/jsii-runtime-go"
)

var functionNames = []string{"api", "worker", "cron", "migrate"}

var (
	codeDirOnce sync.Once
	codeDir     string
)

// testCodeDir returns a directory with placeholder <function>.zip files, so
// the tests do not depend on `make build`.
func testCodeDir(t *testing.T) string {
	t.Helper()
	codeDirOnce.Do(func() {
		dir, err := os.MkdirTemp("", "keyway-infra-code-")
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range functionNames {
			if err := os.WriteFile(filepath.Join(dir, n+".zip"), []byte("placeholder "+n), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		codeDir = dir
	})
	return codeDir
}

func TestMain(m *testing.M) {
	code := m.Run()
	if codeDir != "" {
		_ = os.RemoveAll(codeDir)
	}
	os.Exit(code)
}

func synth(t *testing.T, stage string) (awscdk.Stack, assertions.Template) {
	t.Helper()
	return synthProps(t, &KeywayStackProps{Stage: stage})
}

func synthProps(t *testing.T, props *KeywayStackProps) (awscdk.Stack, assertions.Template) {
	t.Helper()
	return synthWith(t, props, nil)
}

func synthWith(t *testing.T, props *KeywayStackProps, extra func(*keywayStack)) (awscdk.Stack, assertions.Template) {
	t.Helper()
	k, tmpl := synthStack(t, props, extra)
	return k.stack, tmpl
}

func synthStack(t *testing.T, props *KeywayStackProps, extra func(*keywayStack)) (*keywayStack, assertions.Template) {
	t.Helper()
	p := *props
	if p.CodeDir == "" {
		p.CodeDir = testCodeDir(t)
	}
	app := awscdk.NewApp(nil)
	stage := p.Stage
	if stage == "" {
		stage = DefaultStage
	}
	k := newKeywayStack(app, StackName(stage), &p, extra)
	return k, assertions.Template_FromStack(k.stack, nil)
}

// declaredTables returns the logical table names in ../db/dynamo/*.yaml
// (one file per table; tables_gen.go is generated from them).
func declaredTables(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "db", "dynamo", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(f), ".yaml"))
	}
	return names
}

// resources returns the template's resources of one type by logical ID.
func resources(tmpl assertions.Template, typ string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for id, r := range *tmpl.FindResources(jsii.String(typ), nil) {
		out[id] = *r
	}
	return out
}

func props(r map[string]any) map[string]any {
	p, _ := r["Properties"].(map[string]any)
	return p
}

// functionsByName returns the Lambda functions keyed by short name (api, ...),
// with their logical IDs.
func functionsByName(t *testing.T, tmpl assertions.Template, stage string) map[string]struct {
	id string
	r  map[string]any
} {
	t.Helper()
	out := map[string]struct {
		id string
		r  map[string]any
	}{}
	for id, r := range resources(tmpl, "AWS::Lambda::Function") {
		name, _ := props(r)["FunctionName"].(string)
		short, ok := strings.CutPrefix(name, "go-keyway-"+stage+"-")
		if !ok {
			continue // CDK's own provider functions (Trigger) have no name
		}
		out[short] = struct {
			id string
			r  map[string]any
		}{id, r}
	}
	return out
}

func env(r map[string]any) map[string]any {
	e, _ := props(r)["Environment"].(map[string]any)
	v, _ := e["Variables"].(map[string]any)
	return v
}

// roleActions returns every IAM action granted by AWS::IAM::Policy
// resources attached to the given role logical ID.
func roleActions(tmpl assertions.Template, roleID string) []string {
	var actions []string
	for _, r := range resources(tmpl, "AWS::IAM::Policy") {
		p := props(r)
		attached := false
		for _, role := range p["Roles"].([]any) {
			if ref, _ := role.(map[string]any)["Ref"].(string); ref == roleID {
				attached = true
			}
		}
		if !attached {
			continue
		}
		for _, st := range p["PolicyDocument"].(map[string]any)["Statement"].([]any) {
			switch a := st.(map[string]any)["Action"].(type) {
			case string:
				actions = append(actions, a)
			case []any:
				for _, x := range a {
					actions = append(actions, x.(string))
				}
			}
		}
	}
	slices.Sort(actions)
	return slices.Compact(actions)
}

// roleOf returns the logical ID of a function's execution role.
func roleOf(r map[string]any) string {
	return props(r)["Role"].(map[string]any)["Fn::GetAtt"].([]any)[0].(string)
}

func TestStackNamingFollowsStage(t *testing.T) {
	for _, stage := range []string{"dev", "prod"} {
		t.Run(stage, func(t *testing.T) {
			stack, tmpl := synth(t, stage)

			if got, want := *stack.StackName(), "go-keyway-"+stage; got != want {
				t.Errorf("stack name = %q, want %q", got, want)
			}
			tmpl.HasOutput(jsii.String("Stage"), map[string]any{"Value": stage})
			tmpl.HasOutput(jsii.String("ResourcePrefix"), map[string]any{"Value": "go-keyway-" + stage})
			tmpl.HasOutput(jsii.String("TablePrefix"), map[string]any{"Value": "go-keyway-" + stage})

			tags := *stack.Tags().TagValues()
			if got := tags["stage"]; got == nil || *got != stage {
				t.Errorf("stage tag = %v, want %q", got, stage)
			}
			if got := tags["app"]; got == nil || *got != AppName {
				t.Errorf("app tag = %v, want %q", got, AppName)
			}
		})
	}
}

// TestTablesFollowConventions checks every generated table, whatever
// db/dynamo declares: one table per declaration file, named
// go-keyway-<stage>-<table>, on-demand, GSIs projecting everything, and
// removal policy / PITR following KeywayStackProps.Ephemeral.
func TestTablesFollowConventions(t *testing.T) {
	declared := declaredTables(t)
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test", Ephemeral: ephemeral})
			tables := resources(tmpl, "AWS::DynamoDB::GlobalTable")
			var names []string
			for id, r := range tables {
				p := props(r)
				name, _ := p["TableName"].(string)
				names = append(names, strings.TrimPrefix(name, "go-keyway-test-"))
				if !strings.HasPrefix(name, "go-keyway-test-") {
					t.Errorf("%s: TableName %q does not start with go-keyway-test- (use k.name)", id, name)
				}
				if got := p["BillingMode"]; got != "PAY_PER_REQUEST" {
					t.Errorf("%s: BillingMode = %v, want PAY_PER_REQUEST", id, got)
				}
				gsis, _ := p["GlobalSecondaryIndexes"].([]any)
				for _, g := range gsis {
					proj := g.(map[string]any)["Projection"].(map[string]any)
					if proj["ProjectionType"] != "ALL" {
						t.Errorf("%s: GSI %v projection = %v, want ALL", id, g.(map[string]any)["IndexName"], proj["ProjectionType"])
					}
				}
				wantPolicy := "Retain"
				if ephemeral {
					wantPolicy = "Delete"
				}
				if got := r["DeletionPolicy"]; got != wantPolicy {
					t.Errorf("%s: DeletionPolicy = %v, want %s", id, got, wantPolicy)
				}
				for _, rep := range p["Replicas"].([]any) {
					pitr := rep.(map[string]any)["PointInTimeRecoverySpecification"].(map[string]any)
					if got := pitr["PointInTimeRecoveryEnabled"]; got != !ephemeral {
						t.Errorf("%s: PointInTimeRecoveryEnabled = %v, want %v", id, got, !ephemeral)
					}
				}
				tmpl.HasOutput(jsii.String(pascal(strings.TrimPrefix(name, "go-keyway-test-"))+"TableName"), map[string]any{"Value": map[string]any{"Ref": id}})
			}
			slices.Sort(names)
			if !slices.Equal(names, declared) {
				t.Errorf("tables %v, want one per db/dynamo/*.yaml: %v (run make generate)", names, declared)
			}
		})
	}
}

func TestDefaultStage(t *testing.T) {
	stack, _ := synthProps(t, &KeywayStackProps{})
	if got, want := *stack.StackName(), "go-keyway-dev"; got != want {
		t.Errorf("stack name = %q, want %q", got, want)
	}
}

func TestValidateStage(t *testing.T) {
	for _, s := range []string{"dev", "prod", "pr-123"} {
		if err := ValidateStage(s); err != nil {
			t.Errorf("ValidateStage(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{"", "Dev", "1dev", "dev_1", "a-very-long-stage-name"} {
		if err := ValidateStage(s); err == nil {
			t.Errorf("ValidateStage(%q) = nil, want error", s)
		}
	}
}

func TestFunctions(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test", Ephemeral: ephemeral})
			fns := functionsByName(t, tmpl, "test")
			if len(fns) != 4 {
				t.Fatalf("functions %v, want api, worker, cron, migrate", slices.Collect(func(yield func(string) bool) {
					for n := range fns {
						if !yield(n) {
							return
						}
					}
				}))
			}
			wantTimeout := map[string]float64{"api": 29, "worker": 60, "cron": 300, "migrate": 840}
			for _, name := range functionNames {
				f := fns[name]
				p := props(f.r)
				if p["Runtime"] != "provided.al2023" || p["Handler"] != "bootstrap" {
					t.Errorf("%s: runtime %v handler %v, want provided.al2023 / bootstrap", name, p["Runtime"], p["Handler"])
				}
				if arch, _ := p["Architectures"].([]any); len(arch) != 1 || arch[0] != "arm64" {
					t.Errorf("%s: Architectures = %v, want [arm64]", name, p["Architectures"])
				}
				if p["Timeout"] != wantTimeout[name] {
					t.Errorf("%s: Timeout = %v, want %v", name, p["Timeout"], wantTimeout[name])
				}
				e := env(f.r)
				if e["LOG_LEVEL"] != "info" || e["TABLE_PREFIX"] != "go-keyway-test" {
					t.Errorf("%s: LOG_LEVEL/TABLE_PREFIX = %v/%v", name, e["LOG_LEVEL"], e["TABLE_PREFIX"])
				}
				if e["DB_DIALECT"] != "dsql" || e["DB_USER"] != "admin" || e["DSQL_ENDPOINT"] == nil {
					t.Errorf("%s: DB env = %v", name, e)
				}
				if name != "migrate" {
					if e["JOB_MODE"] != "sqs" {
						t.Errorf("%s: JOB_MODE = %v, want sqs", name, e["JOB_MODE"])
					}
					prefix, _ := json.Marshal(e["JOB_QUEUE_URL_PREFIX"])
					if !strings.Contains(string(prefix), "/go-keyway-test-job-") || !strings.Contains(string(prefix), "https://sqs.") {
						t.Errorf("%s: JOB_QUEUE_URL_PREFIX = %s", name, prefix)
					}
				}
				tmpl.HasOutput(jsii.String(strings.ToUpper(name[:1])+name[1:]+"FunctionName"), map[string]any{})
			}

			// Explicit log groups: retention, named after the function, stack removal policy.
			wantPolicy := "Retain"
			if ephemeral {
				wantPolicy = "Delete"
			}
			groups := resources(tmpl, "AWS::Logs::LogGroup")
			if len(groups) != 4 {
				t.Errorf("%d log groups, want 4", len(groups))
			}
			for id, g := range groups {
				name, _ := props(g)["LogGroupName"].(string)
				if !strings.HasPrefix(name, "/aws/lambda/go-keyway-test-") || props(g)["RetentionInDays"] != float64(30) {
					t.Errorf("%s: LogGroupName %q RetentionInDays %v", id, name, props(g)["RetentionInDays"])
				}
				if g["DeletionPolicy"] != wantPolicy {
					t.Errorf("%s: DeletionPolicy = %v, want %s", id, g["DeletionPolicy"], wantPolicy)
				}
			}
		})
	}
}

func TestDatabaseDSQL(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test", Ephemeral: ephemeral})
			clusters := resources(tmpl, "AWS::DSQL::Cluster")
			if len(clusters) != 1 {
				t.Fatalf("%d DSQL clusters, want 1", len(clusters))
			}
			for id, c := range clusters {
				if got := props(c)["DeletionProtectionEnabled"]; got != !ephemeral {
					t.Errorf("%s: DeletionProtectionEnabled = %v, want %v", id, got, !ephemeral)
				}
				want := map[bool]string{false: "Retain", true: "Delete"}[ephemeral]
				if c["DeletionPolicy"] != want {
					t.Errorf("%s: DeletionPolicy = %v, want %s", id, c["DeletionPolicy"], want)
				}
			}
			tmpl.HasOutput(jsii.String("DsqlEndpoint"), map[string]any{})
			tmpl.HasOutput(jsii.String("DsqlClusterArn"), map[string]any{})
			tmpl.HasOutput(jsii.String("PostgresBackend"), map[string]any{"Value": "dsql"})
		})
	}
}

// TestIAM pins the actions each function's role gets.
func TestIAM(t *testing.T) {
	k, tmpl := synthStack(t, &KeywayStackProps{Stage: "test"}, nil)
	fns := functionsByName(t, tmpl, "test")
	dynamo := []string{
		"dynamodb:BatchGetItem", "dynamodb:BatchWriteItem", "dynamodb:ConditionCheckItem", "dynamodb:DeleteItem",
		"dynamodb:DescribeTable", "dynamodb:GetItem", "dynamodb:GetRecords", "dynamodb:GetShardIterator",
		"dynamodb:PutItem", "dynamodb:Query", "dynamodb:Scan", "dynamodb:UpdateItem",
	}
	app := append(slices.Clone(dynamo), "dsql:DbConnectAdmin")
	var send, consume []string
	if len(k.jobs) > 0 { // every function that runs services may enqueue; the worker consumes
		send = []string{"sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:SendMessage"}
		consume = []string{"sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:ReceiveMessage"}
	}
	sorted := func(parts ...[]string) []string {
		s := slices.Concat(parts...)
		slices.Sort(s)
		return slices.Compact(s)
	}
	want := map[string][]string{
		"api":     sorted(app, send),
		"worker":  sorted(app, send, consume),
		"cron":    sorted(app, send),
		"migrate": {"dsql:DbConnectAdmin"},
	}
	for _, name := range functionNames {
		got := roleActions(tmpl, roleOf(fns[name].r))
		if len(declaredTables(t)) == 0 && name != "migrate" {
			continue // no table, no DynamoDB actions
		}
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s: actions\n  %v\nwant\n  %v", name, got, want[name])
		}
	}
}

func TestNeon(t *testing.T) {
	_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test", Postgres: PostgresNeon, NeonSecretName: "keyway/neon"})
	tmpl.ResourceCountIs(jsii.String("AWS::DSQL::Cluster"), jsii.Number(0))
	fns := functionsByName(t, tmpl, "test")
	for _, name := range functionNames {
		e := env(fns[name].r)
		urlVar := "DATABASE_URL"
		if name == "migrate" {
			urlVar = "DATABASE_MIGRATE_URL"
		}
		if e["DB_DIALECT"] != "postgres" || e["DSQL_ENDPOINT"] != nil || e["DB_USER"] != nil {
			t.Errorf("%s: env %v", name, e)
		}
		if want := "{{resolve:secretsmanager:keyway/neon:SecretString:" + urlVar + "::}}"; e[urlVar] != want {
			t.Errorf("%s: %s = %v, want %s", name, urlVar, e[urlVar], want)
		}
		for _, a := range roleActions(tmpl, roleOf(fns[name].r)) {
			if strings.HasPrefix(a, "dsql:") {
				t.Errorf("%s: %s granted without a DSQL cluster", name, a)
			}
		}
	}
	tmpl.HasOutput(jsii.String("PostgresBackend"), map[string]any{"Value": "neon"})
	if outs := *tmpl.FindOutputs(jsii.String("DsqlEndpoint"), nil); len(outs) != 0 {
		t.Error("DsqlEndpoint output without a cluster")
	}
}

func TestPostgresBackendValidation(t *testing.T) {
	for _, p := range []*KeywayStackProps{
		{Postgres: PostgresNeon},
		{NeonSecretName: "x"},
		{Postgres: "mysql"},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("props %+v: want panic", p)
				}
			}()
			synthProps(t, p)
		}()
	}
}

func TestHTTPAPI(t *testing.T) {
	_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test"})
	tmpl.ResourceCountIs(jsii.String("AWS::ApiGatewayV2::Api"), jsii.Number(1))
	tmpl.HasResourceProperties(jsii.String("AWS::ApiGatewayV2::Api"), map[string]any{"ProtocolType": "HTTP", "Name": "go-keyway-test-api"})
	tmpl.HasResourceProperties(jsii.String("AWS::ApiGatewayV2::Integration"), map[string]any{
		"IntegrationType": "AWS_PROXY", "PayloadFormatVersion": "2.0",
	})
	tmpl.HasResourceProperties(jsii.String("AWS::ApiGatewayV2::Route"), map[string]any{"RouteKey": "$default"})
	tmpl.ResourceCountIs(jsii.String("AWS::ApiGatewayV2::Stage"), jsii.Number(1))
	tmpl.HasResourceProperties(jsii.String("AWS::ApiGatewayV2::Stage"), map[string]any{
		"StageName":  "$default",
		"AutoDeploy": true,
		"DefaultRouteSettings": map[string]any{
			"ThrottlingRateLimit":  float64(APIThrottleRateLimit),
			"ThrottlingBurstLimit": float64(APIThrottleBurstLimit),
		},
	})
	tmpl.HasOutput(jsii.String("ApiUrl"), map[string]any{})
}

// TestMigrateTrigger: one Trigger invoking the migrate function's current
// version, and api/worker/cron depend on it, so migrations run before new
// code in a single deploy.
func TestMigrateTrigger(t *testing.T) {
	_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test"})
	trigs := resources(tmpl, "Custom::Trigger")
	if len(trigs) != 1 {
		t.Fatalf("%d triggers, want 1", len(trigs))
	}
	var trigID string
	var trig map[string]any
	for id, r := range trigs {
		trigID, trig = id, r
	}
	p := props(trig)
	if p["InvocationType"] != "RequestResponse" || p["ExecuteOnHandlerChange"] != true || p["Timeout"] != "870000" {
		t.Errorf("trigger properties %v", p)
	}
	// HandlerArn is a Ref to the migrate function's Version.
	ref, _ := p["HandlerArn"].(map[string]any)["Ref"].(string)
	version, ok := resources(tmpl, "AWS::Lambda::Version")[ref]
	fns := functionsByName(t, tmpl, "test")
	if !ok || props(version)["FunctionName"].(map[string]any)["Ref"] != fns["migrate"].id {
		t.Errorf("trigger HandlerArn %v is not a version of the migrate function", p["HandlerArn"])
	}
	for _, name := range []string{"api", "worker", "cron"} {
		deps, _ := fns[name].r["DependsOn"].([]any)
		if !slices.Contains(deps, any(trigID)) {
			t.Errorf("%s does not depend on %s (DependsOn %v)", name, trigID, deps)
		}
	}
	if deps, _ := fns["migrate"].r["DependsOn"].([]any); slices.Contains(deps, any(trigID)) {
		t.Error("migrate must not depend on its own trigger")
	}
}

// TestDeclaredJobsAndCrons checks every job and cron the real stack
// declares (the k.addJob / k.addCron lines in addQueues / addSchedules):
// each job has its queue, DLQ and worker subscription, each cron its
// schedule, and nothing else exists. internal/app's TestJobsMatchInfra /
// TestCronsMatchInfra check that the names match the registered handlers.
func TestDeclaredJobsAndCrons(t *testing.T) {
	k, tmpl := synthStack(t, &KeywayStackProps{Stage: "test"}, nil)
	assertJobsAndCrons(t, tmpl, k, "Retain")
}

// TestJobAndCronHelpers adds one job and one cron through k.addJob and
// k.addCron, exactly as the generator's lines do, on top of the declared ones.
func TestJobAndCronHelpers(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			k, tmpl := synthStack(t, &KeywayStackProps{Stage: "test", Ephemeral: ephemeral}, func(k *keywayStack) {
				k.addJob("test_job")
				k.addCron("test_cron", "rate(1 hour)")
			})
			if !slices.ContainsFunc(k.jobs, func(j jobQueue) bool { return j.name == "test_job" }) ||
				!slices.Contains(k.crons, cronSchedule{"test_cron", "rate(1 hour)"}) {
				t.Fatalf("helpers did not record test_job / test_cron: %v %v", k.jobs, k.crons)
			}
			assertJobsAndCrons(t, tmpl, k, map[bool]string{false: "Retain", true: "Delete"}[ephemeral])
		})
	}
}

// assertJobsAndCrons checks that the template holds exactly the queues,
// subscriptions and schedules of k.jobs and k.crons, each as k.addJob /
// k.addCron must build it.
func assertJobsAndCrons(t *testing.T, tmpl assertions.Template, k *keywayStack, wantPolicy string) {
	t.Helper()
	tmpl.ResourceCountIs(jsii.String("AWS::SQS::Queue"), jsii.Number(2*len(k.jobs)+1)) // + the cron DLQ
	tmpl.ResourceCountIs(jsii.String("AWS::Lambda::EventSourceMapping"), jsii.Number(len(k.jobs)))
	tmpl.ResourceCountIs(jsii.String("AWS::Scheduler::Schedule"), jsii.Number(len(k.crons)))
	tmpl.HasOutput(jsii.String("JobQueueUrlPrefix"), map[string]any{})
	fns := functionsByName(t, tmpl, k.stage)
	for _, j := range k.jobs {
		t.Run("job "+j.name, func(t *testing.T) { assertJob(t, tmpl, fns, k.stage, j.name, wantPolicy) })
	}
	if len(k.jobs) > 0 {
		// IAM: api/worker/cron send, worker consumes, migrate has no SQS access.
		for _, name := range []string{"api", "worker", "cron"} {
			if got := roleActions(tmpl, roleOf(fns[name].r)); !slices.Contains(got, "sqs:SendMessage") {
				t.Errorf("%s cannot send to the job queues: %v", name, got)
			}
		}
		if got := roleActions(tmpl, roleOf(fns["worker"].r)); !slices.Contains(got, "sqs:ReceiveMessage") || !slices.Contains(got, "sqs:DeleteMessage") {
			t.Errorf("worker cannot consume: %v", got)
		}
	}
	if got := roleActions(tmpl, roleOf(fns["migrate"].r)); slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "sqs:") }) {
		t.Errorf("migrate has SQS actions: %v", got)
	}
	for _, c := range k.crons {
		t.Run("cron "+c.name, func(t *testing.T) { assertCron(t, tmpl, fns, k.stage, c.name, c.expression) })
	}
}

// assertJob checks job name's queue, DLQ, worker subscription and outputs.
func assertJob(t *testing.T, tmpl assertions.Template, fns map[string]struct {
	id string
	r  map[string]any
}, stage, name, wantPolicy string) {
	t.Helper()
	var queueID, dlqID string
	queues := resources(tmpl, "AWS::SQS::Queue")
	for id, q := range queues {
		switch props(q)["QueueName"] {
		case "go-keyway-" + stage + "-job-" + name:
			queueID = id
		case "go-keyway-" + stage + "-job-" + name + "-dlq":
			dlqID = id
		default:
			continue
		}
		if q["DeletionPolicy"] != wantPolicy {
			t.Errorf("%s: DeletionPolicy = %v, want %s", id, q["DeletionPolicy"], wantPolicy)
		}
	}
	if queueID == "" || dlqID == "" {
		t.Fatalf("no queue/DLQ named after job %s: %v", name, queues)
	}
	q := props(queues[queueID])
	if q["VisibilityTimeout"] != float64(6*60) {
		t.Errorf("VisibilityTimeout = %v, want 360 (6 × worker timeout)", q["VisibilityTimeout"])
	}
	redrive := q["RedrivePolicy"].(map[string]any)
	if redrive["maxReceiveCount"] != float64(jobMaxReceiveCount) ||
		redrive["deadLetterTargetArn"].(map[string]any)["Fn::GetAtt"].([]any)[0] != dlqID {
		t.Errorf("RedrivePolicy = %v", redrive)
	}
	if p := props(queues[dlqID]); p["MessageRetentionPeriod"] != float64(14*24*3600) {
		t.Errorf("DLQ MessageRetentionPeriod = %v, want 14 days", p["MessageRetentionPeriod"])
	}

	// Worker subscription with partial batch failures.
	tmpl.HasResourceProperties(jsii.String("AWS::Lambda::EventSourceMapping"), map[string]any{
		"FunctionName":          map[string]any{"Ref": fns["worker"].id},
		"EventSourceArn":        map[string]any{"Fn::GetAtt": []any{queueID, "Arn"}},
		"FunctionResponseTypes": []any{"ReportBatchItemFailures"},
		"BatchSize":             float64(jobBatchSize),
		"ScalingConfig":         map[string]any{"MaximumConcurrency": float64(jobMaxConcurrency)},
	})

	id := "Job" + pascal(name)
	tmpl.HasOutput(jsii.String(id+"QueueUrl"), map[string]any{"Value": map[string]any{"Ref": queueID}})
	tmpl.HasOutput(jsii.String(id+"DLQUrl"), map[string]any{"Value": map[string]any{"Ref": dlqID}})
}

// assertCron checks cron name's schedule: expression in UTC, the cron
// function as target, the Input lambdaevent.SchedulerInput decodes, retries.
func assertCron(t *testing.T, tmpl assertions.Template, fns map[string]struct {
	id string
	r  map[string]any
}, stage, name, expression string) {
	t.Helper()
	var found map[string]any
	for _, s := range resources(tmpl, "AWS::Scheduler::Schedule") {
		if p := props(s); p["Name"] == "go-keyway-"+stage+"-cron-"+name {
			found = p
		}
	}
	if found == nil {
		t.Fatalf("no schedule named after cron %s", name)
	}
	if found["ScheduleExpression"] != expression || found["ScheduleExpressionTimezone"] != "Etc/UTC" || found["State"] != "ENABLED" {
		t.Errorf("schedule: %v", found)
	}
	target := found["Target"].(map[string]any)
	if target["Arn"].(map[string]any)["Fn::GetAtt"].([]any)[0] != fns["cron"].id {
		t.Errorf("target %v is not the cron function", target["Arn"])
	}
	var input map[string]string
	if err := json.Unmarshal([]byte(target["Input"].(string)), &input); err != nil {
		t.Fatalf("Input %v: %v", target["Input"], err)
	}
	if want := map[string]string{"cron": name, "scheduled_time": "<aws.scheduler.scheduled-time>"}; fmt.Sprint(input) != fmt.Sprint(want) {
		t.Errorf("Input = %v, want %v", input, want)
	}
	retry := target["RetryPolicy"].(map[string]any)
	if retry["MaximumRetryAttempts"] != float64(cronSchedulerRetryAttempts) || retry["MaximumEventAgeInSeconds"] != float64(3600) {
		t.Errorf("RetryPolicy = %v", retry)
	}
	// Invocations Scheduler cannot deliver go to the cron DLQ.
	dlq, _ := target["DeadLetterConfig"].(map[string]any)
	if arn, _ := dlq["Arn"].(map[string]any); arn == nil || arn["Fn::GetAtt"].([]any)[0] != cronDLQID(t, tmpl, stage) {
		t.Errorf("DeadLetterConfig = %v, want the cron DLQ", target["DeadLetterConfig"])
	}
}

// cronDLQID returns the logical ID of the cron failure queue.
func cronDLQID(t *testing.T, tmpl assertions.Template, stage string) string {
	t.Helper()
	for id, q := range resources(tmpl, "AWS::SQS::Queue") {
		if props(q)["QueueName"] == "go-keyway-"+stage+"-cron-dlq" {
			return id
		}
	}
	t.Fatalf("no queue go-keyway-%s-cron-dlq", stage)
	return ""
}

// TestCronAsyncInvokeConfig: Scheduler invokes the cron function
// asynchronously, so a run that FAILS is retried by Lambda (not by the
// Scheduler retry policy, which covers delivery only). The retries and
// the maximum event age are explicit, and a run that still fails lands in
// the cron DLQ.
func TestCronAsyncInvokeConfig(t *testing.T) {
	for _, ephemeral := range []bool{false, true} {
		t.Run(fmt.Sprintf("ephemeral=%v", ephemeral), func(t *testing.T) {
			_, tmpl := synthProps(t, &KeywayStackProps{Stage: "test", Ephemeral: ephemeral})
			fns := functionsByName(t, tmpl, "test")
			cfgs := resources(tmpl, "AWS::Lambda::EventInvokeConfig")
			if len(cfgs) != 1 {
				t.Fatalf("%d EventInvokeConfigs, want 1 (cron)", len(cfgs))
			}
			dlqID := cronDLQID(t, tmpl, "test")
			for _, c := range cfgs {
				p := props(c)
				if p["FunctionName"].(map[string]any)["Ref"] != fns["cron"].id || p["Qualifier"] != "$LATEST" {
					t.Errorf("EventInvokeConfig target %v %v, want the cron function $LATEST", p["FunctionName"], p["Qualifier"])
				}
				if p["MaximumRetryAttempts"] != float64(cronLambdaRetryAttempts) || p["MaximumEventAgeInSeconds"] != cronMaxEventAge.Seconds() {
					t.Errorf("retries %v / max age %v", p["MaximumRetryAttempts"], p["MaximumEventAgeInSeconds"])
				}
				dest, _ := p["DestinationConfig"].(map[string]any)["OnFailure"].(map[string]any)["Destination"].(map[string]any)
				if dest == nil || dest["Fn::GetAtt"].([]any)[0] != dlqID {
					t.Errorf("OnFailure = %v, want the cron DLQ", p["DestinationConfig"])
				}
			}
			q := resources(tmpl, "AWS::SQS::Queue")[dlqID]
			if props(q)["MessageRetentionPeriod"] != float64(14*24*3600) {
				t.Errorf("cron DLQ retention %v, want 14 days", props(q)["MessageRetentionPeriod"])
			}
			if want := map[bool]string{false: "Retain", true: "Delete"}[ephemeral]; q["DeletionPolicy"] != want {
				t.Errorf("cron DLQ DeletionPolicy %v, want %s", q["DeletionPolicy"], want)
			}
			if got := roleActions(tmpl, roleOf(fns["cron"].r)); !slices.Contains(got, "sqs:SendMessage") {
				t.Errorf("cron cannot send to its DLQ: %v", got)
			}
			tmpl.HasOutput(jsii.String("CronDLQUrl"), map[string]any{"Value": map[string]any{"Ref": dlqID}})
		})
	}
}

func TestHelpersRejectBadInput(t *testing.T) {
	for name, extra := range map[string]func(*keywayStack){
		"job name":       func(k *keywayStack) { k.addJob("Index-Note") },
		"duplicate job":  func(k *keywayStack) { k.addJob("a"); k.addJob("a") },
		"cron name":      func(k *keywayStack) { k.addCron("clean up", "rate(1 hour)") },
		"cron schedule":  func(k *keywayStack) { k.addCron("cleanup", "every hour") },
		"long job name":  func(k *keywayStack) { k.addJob(strings.Repeat("a", maxJobNameLen+1)) },
		"long cron name": func(k *keywayStack) { k.addCron(strings.Repeat("a", maxJobNameLen+1), "rate(1 day)") },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("want panic")
				}
			}()
			synthWith(t, &KeywayStackProps{Stage: "test"}, extra)
		})
	}
}

func TestPascal(t *testing.T) {
	for in, want := range map[string]string{"index_note": "IndexNote", "cleanup": "Cleanup", "a_b2_c": "AB2C"} {
		if got := pascal(in); got != want {
			t.Errorf("pascal(%q) = %q, want %q", in, got, want)
		}
	}
}
