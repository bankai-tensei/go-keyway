package lambdaevent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/aws/aws-lambda-go/lambda"

	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// CommandEvent is the event of a directly invoked command Lambda
// (cmd/migrate): the CLI arguments, e.g. {"args":["version"]}. An empty
// event (no payload, null, {} or "args":[]) runs the default arguments,
// because the CDK Trigger that runs migrations on deploy invokes the
// function without a payload.
type CommandEvent struct {
	Args []string `json:"args"`
}

// CommandResult is the response of a successful invocation.
type CommandResult struct {
	Args []string `json:"args"`
	OK   bool     `json:"ok"`
}

// CommandHandler runs a CLI-style command per invocation.
type CommandHandler struct {
	run         func(ctx context.Context, args []string) error
	defaultArgs []string
	log         *slog.Logger
}

// NewCommandHandler returns a CommandHandler.
func NewCommandHandler(run func(ctx context.Context, args []string) error, defaultArgs []string, log *slog.Logger) *CommandHandler {
	return &CommandHandler{run: run, defaultArgs: defaultArgs, log: log}
}

// StartCommand serves run as a directly invoked Lambda function. It never
// returns.
func StartCommand(run func(ctx context.Context, args []string) error, defaultArgs []string, log *slog.Logger) {
	lambda.Start(NewCommandHandler(run, defaultArgs, log))
}

// Invoke implements lambda.Handler. Any error (a malformed event, or the
// command failing) is returned, so the invocation fails: a deploy-time
// Trigger then fails the CloudFormation deployment. The reason is logged
// too.
func (h *CommandHandler) Invoke(ctx context.Context, payload []byte) ([]byte, error) {
	ctx = logger.WithRequestID(ctx, invocationID(ctx, "command"))
	args, err := h.args(payload)
	if err != nil {
		h.log.ErrorContext(ctx, "command event rejected", slog.String("event", string(payload)), slog.Any("error", err))
		return nil, err
	}
	h.log.InfoContext(ctx, "command started", slog.Any("args", args))
	if err := h.run(ctx, args); err != nil {
		h.log.ErrorContext(ctx, "command failed", slog.Any("args", args), slog.Any("error", err))
		return nil, err
	}
	h.log.InfoContext(ctx, "command done", slog.Any("args", args))
	return json.Marshal(CommandResult{Args: args, OK: true})
}

func (h *CommandHandler) args(payload []byte) ([]string, error) {
	p := bytes.TrimSpace(payload)
	if len(p) == 0 || bytes.Equal(p, []byte("null")) {
		return h.defaultArgs, nil
	}
	var ev CommandEvent
	dec := json.NewDecoder(bytes.NewReader(p))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ev); err != nil {
		return nil, fmt.Errorf("lambdaevent: command event %q is not {\"args\":[...]}: %w", payload, err)
	}
	if len(ev.Args) == 0 {
		return h.defaultArgs, nil
	}
	return ev.Args, nil
}
