// Package lambdaevent adapts the non-HTTP Lambda event sources to the
// transport-neutral dispatch functions built by internal/app:
//
//	SQS (cmd/worker)                      SQSHandler, StartSQS
//	EventBridge Scheduler (cmd/cron)      SchedulerHandler, StartScheduler
//	direct invocation (cmd/migrate)       CommandHandler, StartCommand
//
// It also provides InlineEnqueuer, which runs a job in-process through the
// same SQS adapter (JOB_MODE=inline, local development).
//
// github.com/aws/aws-lambda-go may be imported only here and in
// internal/platform/lambdahttp (depguard), so job and cron handlers stay
// plain func(ctx, payload) error and the event sources can be swapped by
// replacing cmd/*.
package lambdaevent

import (
	"context"

	"github.com/aws/aws-lambda-go/lambdacontext"
	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/platform/lambdahttp"
)

// InLambda reports whether the process runs inside the Lambda runtime.
func InLambda() bool { return lambdahttp.InLambda() }

// invocationID returns the Lambda request ID of the current invocation, or
// a fresh "<prefix>-<uuid>" outside Lambda.
func invocationID(ctx context.Context, prefix string) string {
	if lc, ok := lambdacontext.FromContext(ctx); ok && lc.AwsRequestID != "" {
		return lc.AwsRequestID
	}
	return prefix + "-" + newUUID()
}

func newUUID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}
