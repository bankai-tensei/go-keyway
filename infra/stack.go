package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-cdk-go/awscdk/v2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsapigatewayv2"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsapigatewayv2integrations"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsdsql"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsdynamodb"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsiam"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambda"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambdadestinations"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslambdaeventsources"
	"github.com/aws/aws-cdk-go/awscdk/v2/awslogs"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsscheduler"
	"github.com/aws/aws-cdk-go/awscdk/v2/awsschedulertargets"
	"github.com/aws/aws-cdk-go/awscdk/v2/awssqs"
	"github.com/aws/aws-cdk-go/awscdk/v2/triggers"
	"github.com/aws/constructs-go/constructs/v10"
	"github.com/aws/jsii-runtime-go"
)

const (
	// AppName is the base of the stack name and of every physical resource name.
	AppName = "go-keyway"
	// DefaultStage is used when no `-c stage=...` is given.
	DefaultStage = "dev"
	// DefaultCodeDir is where `make build` puts <function>.zip, relative to infra/.
	DefaultCodeDir = "../dist"
)

// API throttling of the $default stage, for the whole API. The API is
// unauthenticated (authentication is out of scope for the template), so
// these limits are what bounds abuse and cost. Raise them deliberately.
const (
	APIThrottleRateLimit  = 20 // steady-state requests per second
	APIThrottleBurstLimit = 40 // bucket size
)

// Function settings.
const (
	logLevel = "info" // LOG_LEVEL of every function

	apiMemoryMB, apiTimeout       = 512, 29 * time.Second // API Gateway gives up after 30s
	workerMemoryMB, workerTimeout = 512, 60 * time.Second // one SQS batch
	cronMemoryMB, cronTimeout     = 512, 5 * time.Minute
	// migrate: 14 minutes, not the Lambda maximum of 15, so that a timeout
	// is reported to the deploy-time Trigger (whose own provider function
	// stops at 15 minutes) as a function error instead of a hung custom
	// resource. migrateTriggerTimeout is the Trigger's wait for it.
	migrateMemoryMB, migrateTimeout = 256, 14 * time.Minute
	migrateTriggerTimeout           = migrateTimeout + 30*time.Second
)

// Job queue settings (k.addJob).
const (
	// jobVisibilityTimeout must be at least 6 × the worker timeout (AWS
	// guidance for Lambda event sources), so a message is not redelivered
	// while a batch is still running.
	jobVisibilityTimeout = 6 * workerTimeout
	jobMaxReceiveCount   = 5 // deliveries before a message moves to the DLQ
	jobBatchSize         = 10
	jobDLQRetention      = 14 * 24 * time.Hour
	// jobMaxConcurrency caps the concurrent worker invocations of EACH job
	// queue (the event source mapping's MaximumConcurrency; 2 is the AWS
	// minimum). Every worker instance opens up to DB_MAX_CONNS (default 2)
	// database connections, so jobs can hold up to
	// jobMaxConcurrency × DB_MAX_CONNS × <number of job queues> connections
	// at once, on top of api and cron. Raise it together with the database
	// capacity, not instead of it.
	jobMaxConcurrency = 5
)

// Cron settings (k.addCron). EventBridge Scheduler invokes the cron
// function asynchronously, so there are two retry layers:
//
//   - cronSchedulerRetryAttempts: Scheduler retries DELIVERING the event
//     (the Invoke call is throttled or fails). An event it cannot deliver
//     within cronMaxEventAge goes to the cron DLQ.
//   - cronLambdaRetryAttempts: Lambda retries a run that FAILED (the
//     handler returned an error or timed out), the async-invoke retry
//     (0-2). A run that still fails, or is older than cronMaxEventAge,
//     goes to the cron DLQ (the on-failure destination).
//
// Either way a cron run may happen more than once: cron handlers must be
// idempotent (docs/agents/jobs-cron.md 「cron の規則」).
const (
	cronSchedulerRetryAttempts = 3
	cronLambdaRetryAttempts    = 2
	cronMaxEventAge            = time.Hour
	cronDLQRetention           = 14 * 24 * time.Hour
)

// cronScheduleForms are the schedule expression forms addCron accepts. A
// cron is recurring, so EventBridge Scheduler's one-off at(...) is not one.
// `go run ./tools/gen cron` accepts the same list (TestScheduleFormsMatchInfra
// in tools/gen/internal/jobcron parses this declaration).
var cronScheduleForms = []string{"rate(", "cron("}

// Database users (DB_USER). "admin" signs admin tokens and needs
// dsql:DbConnectAdmin; any other role needs dsql:DbConnect.
const (
	migrateDBUser = "admin" // migrations run DDL: always admin
	// TODO(dsql-app-role): switch api/worker/cron to a custom role with
	// dsql:DbConnect (CREATE ROLE ... WITH LOGIN and AWS IAM GRANT <role> TO
	// '<their Lambda role ARN>', then GRANT the table privileges). Changing
	// this constant changes DB_USER and the IAM action of the three
	// functions (dsqlConnectAction); the role itself must exist first.
	appDBUser = "admin"
)

// PostgresBackend selects where the Postgres resources live (`-c postgres=`).
type PostgresBackend string

const (
	// PostgresDSQL creates an Aurora DSQL cluster in the stack (default).
	PostgresDSQL PostgresBackend = "dsql"
	// PostgresNeon uses an external Neon database whose connection strings
	// are in a Secrets Manager secret (`-c neonSecret=<name>`), a JSON
	// object with DATABASE_URL (pooler endpoint) and DATABASE_MIGRATE_URL
	// (direct endpoint). No DSQL cluster is created.
	// UNVERIFIED against a real Neon project.
	PostgresNeon PostgresBackend = "neon"
)

// Stages become part of physical names (tables, queues, functions), so keep
// them to characters every AWS service accepts.
var stagePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// ValidateStage reports whether stage can be used in resource names.
func ValidateStage(stage string) error {
	if !stagePattern.MatchString(stage) {
		return fmt.Errorf("invalid stage %q: must match %s", stage, stagePattern)
	}
	return nil
}

// jobNamePattern and maxJobNameLen mirror domain.JobNamePattern and
// domain.MaxJobNameLen in the application (a separate Go module).
var jobNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

const maxJobNameLen = 32

// StackName returns the CloudFormation stack name for a stage, e.g. "go-keyway-dev".
func StackName(stage string) string { return AppName + "-" + stage }

// KeywayStackProps configures NewKeywayStack.
type KeywayStackProps struct {
	awscdk.StackProps
	// Stage selects the deployment (dev, prod, ...). Empty means DefaultStage.
	Stage string
	// Ephemeral marks a throwaway stack (tests, demos): stateful resources
	// (tables, queues, log groups, the DSQL cluster) are destroyed with the
	// stack, tables get no point-in-time recovery and the cluster no
	// deletion protection. The default (false) retains them. `-c ephemeral=true`.
	Ephemeral bool
	// Postgres selects the Postgres backend. Empty means PostgresDSQL.
	Postgres PostgresBackend
	// NeonSecretName names the Secrets Manager secret of PostgresNeon.
	NeonSecretName string
	// CodeDir holds api.zip, worker.zip, cron.zip and migrate.zip (`make
	// build`). Empty means DefaultCodeDir.
	CodeDir string
}

// jobQueue is one job's queue pair (k.addJob).
type jobQueue struct {
	name       string
	queue, dlq awssqs.Queue
}

// cronSchedule is one cron's schedule (k.addCron).
type cronSchedule struct {
	name, expression string
}

// keywayStack carries what the add* steps share.
type keywayStack struct {
	stack     awscdk.Stack
	stage     string
	prefix    string // "<AppName>-<stage>"; see name()
	ephemeral bool   // see KeywayStackProps.Ephemeral
	postgres  PostgresBackend
	neon      string // NeonSecretName
	codeDir   string

	// dsql is the cluster (PostgresDSQL only; nil for Neon).
	dsql awsdsql.CfnCluster
	// tables are the DynamoDB tables (tables_gen.go).
	tables *Tables
	// The four functions (addFunctions).
	api, worker, cron, migrate awslambda.Function
	// jobs are the job queues, in k.addJob order.
	jobs []jobQueue
	// crons are the schedules, in k.addCron order.
	crons []cronSchedule
	// cronDLQ receives cron runs that failed after Lambda's retries and
	// events Scheduler could not deliver (addCronFailureHandling).
	cronDLQ awssqs.Queue
	// httpAPI and its $default stage (addAPI).
	httpAPI awsapigatewayv2.HttpApi
	stageV2 awsapigatewayv2.HttpStage
}

// NewKeywayStack builds the single application stack.
//
// Resources are added in dependency order, one function per concern:
//
//	addDatabase   Aurora DSQL cluster (or nothing, for Neon)
//	addTables     DynamoDB tables (generated into tables_gen.go from db/dynamo/*.yaml)
//	addFunctions  api / worker / cron / migrate Lambdas from <CodeDir>/<name>.zip,
//	              plus the Trigger that runs migrate before the others
//	addCronFailureHandling  cron async-invoke retries + the cron DLQ
//	addQueues    per-job SQS queue + DLQ + worker event source  (gen:insert:infra-jobs)
//	addAPI        HTTP API (API Gateway v2) in front of the api Lambda
//	addSchedules  EventBridge Scheduler schedules                (gen:insert:infra-crons)
//	addOutputs    what a smoke test needs
func NewKeywayStack(scope constructs.Construct, id string, props *KeywayStackProps) awscdk.Stack {
	return newKeywayStack(scope, id, props, nil).stack
}

// newKeywayStack is NewKeywayStack; tests pass extra to add jobs and crons
// through the helpers (it runs after addSchedules, before addOutputs).
func newKeywayStack(scope constructs.Construct, id string, props *KeywayStackProps, extra func(k *keywayStack)) *keywayStack {
	var p KeywayStackProps
	if props != nil {
		p = *props
	}
	if p.Stage == "" {
		p.Stage = DefaultStage
	}
	if p.Postgres == "" {
		p.Postgres = PostgresDSQL
	}
	if p.CodeDir == "" {
		p.CodeDir = DefaultCodeDir
	}
	if err := ValidateStage(p.Stage); err != nil {
		panic(err)
	}
	switch {
	case p.Postgres == PostgresDSQL && p.NeonSecretName != "":
		panic(fmt.Errorf("a Neon secret is set but postgres=%s", p.Postgres))
	case p.Postgres == PostgresNeon && p.NeonSecretName == "":
		panic(fmt.Errorf("postgres=%s needs the Secrets Manager secret name (-c neonSecret=<name>)", p.Postgres))
	case p.Postgres != PostgresDSQL && p.Postgres != PostgresNeon:
		panic(fmt.Errorf("unknown postgres backend %q: want %s or %s", p.Postgres, PostgresDSQL, PostgresNeon))
	}

	sprops := p.StackProps
	if sprops.StackName == nil {
		sprops.StackName = jsii.String(StackName(p.Stage))
	}
	if sprops.Description == nil {
		sprops.Description = jsii.String(fmt.Sprintf("%s (%s)", AppName, p.Stage))
	}
	// cdk.json enables @aws-cdk/core:explicitStackTags, so stack-level tags
	// are set here rather than via Tags.Of(stack).
	tags := map[string]*string{}
	if sprops.Tags != nil {
		for k, v := range *sprops.Tags {
			tags[k] = v
		}
	}
	tags["app"] = jsii.String(AppName)
	tags["stage"] = jsii.String(p.Stage)
	sprops.Tags = &tags

	k := &keywayStack{
		stack:     awscdk.NewStack(scope, jsii.String(id), &sprops),
		stage:     p.Stage,
		prefix:    StackName(p.Stage),
		ephemeral: p.Ephemeral,
		postgres:  p.Postgres,
		neon:      p.NeonSecretName,
		codeDir:   p.CodeDir,
	}

	k.addDatabase()
	k.addTables()
	k.addFunctions()
	k.addCronFailureHandling()
	k.addQueues()
	k.addAPI()
	k.addSchedules()
	if extra != nil {
		extra(k)
	}
	k.addOutputs()

	return k
}

// name returns the physical name for a resource: "<AppName>-<stage>-<suffix>".
// The application derives table names and queue URLs from the same prefix
// (TABLE_PREFIX, JOB_QUEUE_URL_PREFIX), so all physical names must go
// through here.
func (k *keywayStack) name(suffix string) string { return k.prefix + "-" + suffix }

// dataRemovalPolicy is the removal policy of stateful resources (tables,
// queues, log groups, the DSQL cluster): destroyed with an ephemeral stack,
// retained otherwise.
func (k *keywayStack) dataRemovalPolicy() awscdk.RemovalPolicy {
	if k.ephemeral {
		return awscdk.RemovalPolicy_DESTROY
	}
	return awscdk.RemovalPolicy_RETAIN
}

// pointInTimeRecovery is the PITR setting of every table: on, except in
// ephemeral stacks.
func (k *keywayStack) pointInTimeRecovery() *awsdynamodb.PointInTimeRecoverySpecification {
	return &awsdynamodb.PointInTimeRecoverySpecification{PointInTimeRecoveryEnabled: jsii.Bool(!k.ephemeral)}
}

// addDatabase creates the Aurora DSQL cluster (L1: aws-cdk-go v2.278.0 has
// no stable L2 for DSQL). No VPC, NAT or RDS Proxy: the functions connect
// to the public endpoint with IAM tokens.
//
// Verified on AWS (2026-12-03, ap-northeast-1): the CloudFormation
// properties, the endpoint format and IAM auth as admin.
func (k *keywayStack) addDatabase() {
	if k.postgres != PostgresDSQL {
		return
	}
	k.dsql = awsdsql.NewCfnCluster(k.stack, jsii.String("Database"), &awsdsql.CfnClusterProps{
		DeletionProtectionEnabled: jsii.Bool(!k.ephemeral),
	})
	k.dsql.ApplyRemovalPolicy(k.dataRemovalPolicy(), nil)
}

// dsqlEndpoint is DSQL_ENDPOINT: <cluster-id>.dsql.<region>.on.aws.
func (k *keywayStack) dsqlEndpoint() *string {
	return awscdk.Fn_Join(jsii.String(""), &[]*string{
		k.dsql.AttrIdentifier(), jsii.String(".dsql."), k.stack.Region(), jsii.String(".on.aws"),
	})
}

// dsqlConnectAction is the IAM action that signs a token for user.
func dsqlConnectAction(user string) string {
	if user == "admin" {
		return "dsql:DbConnectAdmin"
	}
	return "dsql:DbConnect"
}

// addTables defines the DynamoDB tables. They are generated into
// tables_gen.go from db/dynamo/*.yaml by `go run ./tools/gen dynamo`
// (make generate); do not hand-write tables here.
func (k *keywayStack) addTables() {
	k.tables = newTables(k)
}

// jobQueueURLPrefix is JOB_QUEUE_URL_PREFIX: the URL of job <name>'s queue
// is this + <name> (the queues are named k.name("job-<name>")).
func (k *keywayStack) jobQueueURLPrefix() *string {
	return jsii.String(fmt.Sprintf("https://sqs.%s.%s/%s/%s",
		*k.stack.Region(), *k.stack.UrlSuffix(), *k.stack.Account(), k.name("job-")))
}

// addFunctions creates the four functions and the Trigger that runs
// migrations before api/worker/cron are created or updated.
func (k *keywayStack) addFunctions() {
	k.api = k.newFunction("api", "HTTP API (API Gateway HTTP API, payload 2.0)", apiMemoryMB, apiTimeout, k.appEnv())
	k.worker = k.newFunction("worker", "Job worker (SQS, partial batch failures)", workerMemoryMB, workerTimeout, k.appEnv())
	k.cron = k.newFunction("cron", "Cron runner (EventBridge Scheduler)", cronMemoryMB, cronTimeout, k.appEnv())
	k.migrate = k.newFunction("migrate", "Schema migrations (run by the deploy-time Trigger)", migrateMemoryMB, migrateTimeout, k.migrateEnv())

	for _, fn := range []awslambda.Function{k.api, k.worker, k.cron} {
		for _, t := range k.tables.All() {
			t.GrantReadWriteData(fn)
		}
		k.grantDatabase(fn, appDBUser)
	}
	k.grantDatabase(k.migrate, migrateDBUser)

	// Migrations at deploy: the Trigger invokes the migrate function
	// (synchronously, without a payload → `up`) whenever the function's
	// current version changes, i.e. its code (which embeds db/migrations)
	// or its configuration. api/worker/cron depend on it, so in one
	// `cdk deploy` the schema is migrated before the new code is deployed,
	// and a failed migration fails the deployment.
	//
	// A CloudFormation rollback does NOT roll the schema back: migrations
	// must be expand-only (docs/agents/postgres.md 「マイグレーション」, infra/README.md).
	triggers.NewTrigger(k.stack, jsii.String("MigrateTrigger"), &triggers.TriggerProps{
		Handler:                k.migrate,
		Timeout:                duration(migrateTriggerTimeout),
		InvocationType:         triggers.InvocationType_REQUEST_RESPONSE,
		ExecuteOnHandlerChange: jsii.Bool(true),
		ExecuteBefore:          &[]constructs.Construct{k.api, k.worker, k.cron},
	})
}

// addCronFailureHandling sets the cron function's async-invoke retries
// and maximum event age explicitly (see the cron settings), and creates
// the cron DLQ: the on-failure destination of a run that still fails, and
// (addCron) the dead-letter queue of every schedule. Nothing consumes it:
// a message there means a cron run was lost; read it, fix the cause, and
// let the next scheduled run catch up (cron handlers compute their work
// from ScheduledTime and are idempotent).
func (k *keywayStack) addCronFailureHandling() {
	k.cronDLQ = awssqs.NewQueue(k.stack, jsii.String("CronDLQ"), &awssqs.QueueProps{
		QueueName:       jsii.String(k.name("cron-dlq")),
		RetentionPeriod: duration(cronDLQRetention),
		Encryption:      awssqs.QueueEncryption_SQS_MANAGED,
		EnforceSSL:      jsii.Bool(true),
		RemovalPolicy:   k.dataRemovalPolicy(),
	})
	k.cron.ConfigureAsyncInvoke(&awslambda.EventInvokeConfigOptions{
		RetryAttempts: jsii.Number(cronLambdaRetryAttempts),
		MaxEventAge:   duration(cronMaxEventAge),
		OnFailure:     awslambdadestinations.NewSqsDestination(k.cronDLQ),
	})
}

// newFunction creates one Go function from <codeDir>/<name>.zip with an
// explicit log group.
func (k *keywayStack) newFunction(name, description string, memoryMB int, timeout time.Duration, env map[string]*string) awslambda.Function {
	id := strings.ToUpper(name[:1]) + name[1:]
	logGroup := awslogs.NewLogGroup(k.stack, jsii.String(id+"LogGroup"), &awslogs.LogGroupProps{
		LogGroupName:  jsii.String("/aws/lambda/" + k.name(name)),
		Retention:     awslogs.RetentionDays_ONE_MONTH,
		RemovalPolicy: k.dataRemovalPolicy(),
	})
	return awslambda.NewFunction(k.stack, jsii.String(id+"Function"), &awslambda.FunctionProps{
		FunctionName: jsii.String(k.name(name)),
		Description:  jsii.String(fmt.Sprintf("%s: %s", k.prefix, description)),
		Runtime:      awslambda.Runtime_PROVIDED_AL2023(),
		Architecture: awslambda.Architecture_ARM_64(),
		Handler:      jsii.String("bootstrap"),
		Code:         awslambda.Code_FromAsset(jsii.String(filepath.Join(k.codeDir, name+".zip")), nil),
		MemorySize:   jsii.Number(float64(memoryMB)),
		Timeout:      duration(timeout),
		Environment:  &env,
		LogGroup:     logGroup,
	})
}

// appEnv is the environment of api, worker and cron. Everything follows a
// naming convention, so adding a table or a job adds no variable.
func (k *keywayStack) appEnv() map[string]*string {
	env := k.postgresEnv(appDBUser, "DATABASE_URL")
	env["LOG_LEVEL"] = jsii.String(logLevel)
	env["TABLE_PREFIX"] = jsii.String(k.prefix)
	env["JOB_MODE"] = jsii.String("sqs")
	env["JOB_QUEUE_URL_PREFIX"] = k.jobQueueURLPrefix()
	return env
}

// migrateEnv is the environment of migrate. TABLE_PREFIX is required by
// its config on AWS, although it never touches DynamoDB there.
func (k *keywayStack) migrateEnv() map[string]*string {
	env := k.postgresEnv(migrateDBUser, "DATABASE_MIGRATE_URL")
	env["LOG_LEVEL"] = jsii.String(logLevel)
	env["TABLE_PREFIX"] = jsii.String(k.prefix)
	return env
}

// postgresEnv is the database part of a function's environment: DSQL
// endpoint and role, or the Neon connection string read from Secrets
// Manager (urlVar: DATABASE_URL or DATABASE_MIGRATE_URL).
func (k *keywayStack) postgresEnv(dbUser, urlVar string) map[string]*string {
	switch k.postgres {
	case PostgresNeon:
		// A CloudFormation dynamic reference: resolved at deploy time into
		// the function's (KMS-encrypted) environment. Rotating the secret
		// needs a redeploy. UNVERIFIED against a real Neon project.
		url := awscdk.SecretValue_SecretsManager(jsii.String(k.neon), &awscdk.SecretsManagerSecretOptions{
			JsonField: jsii.String(urlVar),
		})
		return map[string]*string{
			"DB_DIALECT": jsii.String("postgres"),
			urlVar:       url.UnsafeUnwrap(),
		}
	default:
		return map[string]*string{
			"DB_DIALECT":    jsii.String("dsql"),
			"DSQL_ENDPOINT": k.dsqlEndpoint(),
			"DB_USER":       jsii.String(dbUser),
		}
	}
}

// grantDatabase lets fn sign DSQL tokens for dbUser on the cluster.
// Verified on AWS for admin (dsql:DbConnectAdmin, 2026-12-03); a custom
// role (dsql:DbConnect) is UNVERIFIED.
func (k *keywayStack) grantDatabase(fn awslambda.Function, dbUser string) {
	if k.dsql == nil {
		return
	}
	fn.AddToRolePolicy(awsiam.NewPolicyStatement(&awsiam.PolicyStatementProps{
		Actions:   jsii.Strings(dsqlConnectAction(dbUser)),
		Resources: jsii.Strings(*k.dsql.AttrResourceArn()),
	}))
}

// addQueues creates the queues of every job. One k.addJob line per job,
// appended directly above the marker by `go run ./tools/gen job`; the
// names must match the jobs registered in internal/app/jobs.go
// (TestJobsMatchInfra in internal/app checks it).
func (k *keywayStack) addQueues() {
	k.addJob("index_note")
	// gen:insert:infra-jobs
}

// addJob creates job name's queue (k.name("job-<name>"), the URL the
// application derives from JOB_QUEUE_URL_PREFIX) and its dead-letter
// queue, subscribes the worker with ReportBatchItemFailures, and lets api,
// worker and cron send to it (any service may enqueue a job, and services
// run in all three).
func (k *keywayStack) addJob(name string) {
	if len(name) > maxJobNameLen || !jobNamePattern.MatchString(name) {
		panic(fmt.Errorf("job name %q must match %s and be at most %d characters", name, jobNamePattern, maxJobNameLen))
	}
	for _, j := range k.jobs {
		if j.name == name {
			panic(fmt.Errorf("job %q added twice", name))
		}
	}
	id := "Job" + pascal(name)
	dlq := awssqs.NewQueue(k.stack, jsii.String(id+"DLQ"), &awssqs.QueueProps{
		QueueName:       jsii.String(k.name("job-" + name + "-dlq")),
		RetentionPeriod: duration(jobDLQRetention),
		Encryption:      awssqs.QueueEncryption_SQS_MANAGED,
		EnforceSSL:      jsii.Bool(true),
		RemovalPolicy:   k.dataRemovalPolicy(),
	})
	queue := awssqs.NewQueue(k.stack, jsii.String(id+"Queue"), &awssqs.QueueProps{
		QueueName:         jsii.String(k.name("job-" + name)),
		VisibilityTimeout: duration(jobVisibilityTimeout),
		Encryption:        awssqs.QueueEncryption_SQS_MANAGED,
		EnforceSSL:        jsii.Bool(true),
		RemovalPolicy:     k.dataRemovalPolicy(),
		DeadLetterQueue:   &awssqs.DeadLetterQueue{Queue: dlq, MaxReceiveCount: jsii.Number(jobMaxReceiveCount)},
	})
	k.worker.AddEventSource(awslambdaeventsources.NewSqsEventSource(queue, &awslambdaeventsources.SqsEventSourceProps{
		BatchSize:               jsii.Number(jobBatchSize),
		ReportBatchItemFailures: jsii.Bool(true),
		MaxConcurrency:          jsii.Number(jobMaxConcurrency),
	}))
	for _, fn := range []awslambda.Function{k.api, k.worker, k.cron} {
		queue.GrantSendMessages(fn)
	}
	k.jobs = append(k.jobs, jobQueue{name: name, queue: queue, dlq: dlq})
}

// addAPI puts an HTTP API (payload format 2.0) in front of the api
// function, with a throttled $default stage.
func (k *keywayStack) addAPI() {
	k.httpAPI = awsapigatewayv2.NewHttpApi(k.stack, jsii.String("HttpApi"), &awsapigatewayv2.HttpApiProps{
		ApiName:     jsii.String(k.name("api")),
		Description: jsii.String(k.prefix + " HTTP API (unauthenticated)"),
		DefaultIntegration: awsapigatewayv2integrations.NewHttpLambdaIntegration(jsii.String("ApiIntegration"), k.api,
			&awsapigatewayv2integrations.HttpLambdaIntegrationProps{
				PayloadFormatVersion: awsapigatewayv2.PayloadFormatVersion_VERSION_2_0(),
			}),
		CreateDefaultStage: jsii.Bool(false),
	})
	k.stageV2 = awsapigatewayv2.NewHttpStage(k.stack, jsii.String("HttpApiDefaultStage"), &awsapigatewayv2.HttpStageProps{
		HttpApi:    k.httpAPI,
		StageName:  jsii.String("$default"),
		AutoDeploy: jsii.Bool(true),
		Throttle: &awsapigatewayv2.ThrottleSettings{
			RateLimit:  jsii.Number(APIThrottleRateLimit),
			BurstLimit: jsii.Number(APIThrottleBurstLimit),
		},
	})
}

// addSchedules creates the schedule of every cron. One k.addCron line per
// cron, appended directly above the marker by `go run ./tools/gen cron`;
// the names must match the crons registered in internal/app/cron.go
// (TestCronsMatchInfra in internal/app checks it).
func (k *keywayStack) addSchedules() {
	k.addCron("cleanup", "rate(1 hour)")
	// gen:insert:infra-crons
}

// addCron schedules cron name with an EventBridge Scheduler expression
// ("rate(1 hour)", "cron(0 3 * * ? *)", UTC), targeting the cron function
// with the Input lambdaevent.SchedulerInput expects:
//
//	{"cron":"<name>","scheduled_time":"<aws.scheduler.scheduled-time>"}
//
// Scheduler retries delivering the event cronSchedulerRetryAttempts times
// within cronMaxEventAge and sends what it cannot deliver to the cron DLQ.
// A run that fails is retried by Lambda (cronLambdaRetryAttempts, see
// addCronFailureHandling), not by Scheduler.
func (k *keywayStack) addCron(name, expression string) {
	if len(name) > maxJobNameLen || !jobNamePattern.MatchString(name) {
		panic(fmt.Errorf("cron name %q must match %s and be at most %d characters", name, jobNamePattern, maxJobNameLen))
	}
	if !slices.ContainsFunc(cronScheduleForms, func(p string) bool { return strings.HasPrefix(expression, p) }) {
		panic(fmt.Errorf("cron %q: schedule %q must be rate(...) or cron(...) (a cron is recurring; there is no at(...))", name, expression))
	}
	awsscheduler.NewSchedule(k.stack, jsii.String("Cron"+pascal(name)), &awsscheduler.ScheduleProps{
		ScheduleName: jsii.String(k.name("cron-" + name)),
		Description:  jsii.String(fmt.Sprintf("%s: cron %s", k.prefix, name)),
		Schedule:     awsscheduler.ScheduleExpression_Expression(jsii.String(expression), awscdk.TimeZone_ETC_UTC()),
		Target: awsschedulertargets.NewLambdaInvoke(k.cron, &awsschedulertargets.ScheduleTargetBaseProps{
			Input: awsscheduler.ScheduleTargetInput_FromObject(map[string]any{
				"cron":           name,
				"scheduled_time": awsscheduler.ContextAttribute_ScheduledTime(),
			}),
			RetryAttempts:   jsii.Number(cronSchedulerRetryAttempts),
			MaxEventAge:     duration(cronMaxEventAge),
			DeadLetterQueue: k.cronDLQ,
		}),
	})
	k.crons = append(k.crons, cronSchedule{name: name, expression: expression})
}

// addOutputs exports what a smoke test and `make test-contract` against the
// deployed stores need (see infra/README.md).
func (k *keywayStack) addOutputs() {
	out := func(id string, value *string, description string) {
		awscdk.NewCfnOutput(k.stack, jsii.String(id), &awscdk.CfnOutputProps{Value: value, Description: jsii.String(description)})
	}
	out("Stage", jsii.String(k.stage), "Deployment stage of this stack")
	out("ResourcePrefix", jsii.String(k.prefix), "Prefix of physical resource names (tables, queues, functions)")
	out("ApiUrl", k.stageV2.Url(), "Base URL of the HTTP API ($default stage)")
	out("PostgresBackend", jsii.String(string(k.postgres)), "Postgres backend: dsql | neon")
	if k.dsql != nil {
		out("DsqlEndpoint", k.dsqlEndpoint(), "DSQL_ENDPOINT (DB_DIALECT=dsql)")
		out("DsqlClusterArn", k.dsql.AttrResourceArn(), "ARN of the Aurora DSQL cluster")
	}
	out("TablePrefix", jsii.String(k.prefix), "TABLE_PREFIX: physical table name = <TablePrefix>-<table>")
	for _, t := range k.tables.All() {
		out(*t.Node().Id()+"Name", t.TableName(), "DynamoDB table")
	}
	out("JobQueueUrlPrefix", k.jobQueueURLPrefix(), "JOB_QUEUE_URL_PREFIX: queue URL = <prefix><job name>")
	for _, j := range k.jobs {
		id := "Job" + pascal(j.name)
		out(id+"QueueUrl", j.queue.QueueUrl(), "SQS queue of job "+j.name)
		out(id+"DLQUrl", j.dlq.QueueUrl(), "Dead-letter queue of job "+j.name)
	}
	out("CronDLQUrl", k.cronDLQ.QueueUrl(), "Failed cron runs and undeliverable schedule events")
	for _, f := range []struct {
		id string
		fn awslambda.Function
	}{{"Api", k.api}, {"Worker", k.worker}, {"Cron", k.cron}, {"Migrate", k.migrate}} {
		out(f.id+"FunctionName", f.fn.FunctionName(), "Lambda function")
	}
}

// pascal turns a snake_case name into PascalCase for construct IDs
// ("index_note" → "IndexNote").
func pascal(name string) string {
	var b strings.Builder
	for part := range strings.SplitSeq(name, "_") {
		if part != "" {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
	}
	return b.String()
}

func duration(d time.Duration) awscdk.Duration {
	return awscdk.Duration_Seconds(jsii.Number(d.Seconds()))
}
