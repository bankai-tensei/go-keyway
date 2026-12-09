// Command worker runs jobs: in Lambda, as the function triggered by every
// job queue (lambdaevent.StartSQS, partial batch failures).
//
// Outside Lambda there is no queue to consume. Jobs enqueued by the local
// API run inline, inside cmd/api (JOB_MODE=inline, the default locally). To
// run one job by hand, through the same SQS adapter and dispatcher:
//
//	go run ./cmd/worker <job> '<json payload>'
//
// cmd/* only wires config, logger and internal/app (depguard).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bankai-tensei/go-keyway/internal/app"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

const cleanupTimeout = 10 * time.Second

const usage = `usage: go run ./cmd/worker <job> '<json payload>'

The worker consumes SQS in Lambda only. Locally, jobs enqueued by cmd/api
run inline inside the API process (JOB_MODE=inline, the default outside
Lambda), through the same dispatcher. This command runs a single job by
hand, e.g.:

  go run ./cmd/worker sync_user '{"user_id":"0193..."}'`

var errUsage = errors.New("usage")

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "worker:", err)
		if errors.Is(err, errUsage) {
			_, _ = fmt.Fprintln(os.Stderr, usage)
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	inLambda := lambdaevent.InLambda()
	if !inLambda && len(args) != 2 {
		return fmt.Errorf("%w: want <job> '<json payload>', got %d argument(s)", errUsage, len(args))
	}
	cfg, err := config.LoadWorker()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dispatch, cleanup, err := app.NewWorker(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if err := cleanup(cctx); err != nil {
			log.ErrorContext(ctx, "cleanup failed", slog.Any("error", err))
		}
	}()

	if inLambda {
		lambdaevent.StartSQS(dispatch, log) // never returns
		return nil
	}
	return lambdaevent.NewSQSHandler(dispatch, log).RunOne(ctx, jobqueue.Message{Job: args[0], Body: []byte(args[1])})
}
