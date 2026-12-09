// Command migrate applies db/migrations (embedded in the binary) to the
// configured Postgres database (local, Neon or Aurora DSQL).
//
//	go run ./cmd/migrate up | version | force <n> | unlock
//
// In Lambda the same binary runs app.Migrator.Run with the arguments from
// the event, {"args":["version"]}; an empty event runs "up". The CDK Trigger
// invokes it without a payload on every deploy that changes the migrate
// function (its code embeds the migrations), before the new api/worker/cron
// code is deployed. A failure is returned as the invocation's error, which
// fails the deployment; the reason is in the function's log.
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
	"github.com/bankai-tensei/go-keyway/internal/platform/lambdaevent"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

const cleanupTimeout = 10 * time.Second

// lambdaDefaultArgs run when the Lambda event carries no arguments.
var lambdaDefaultArgs = []string{"up"}

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "migrate:", err)
		if errors.Is(err, app.ErrMigrateUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.LoadMigrate()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	m, cleanup, err := app.NewMigrator(ctx, cfg, log)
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

	if lambdaevent.InLambda() {
		lambdaevent.StartCommand(m.Run, lambdaDefaultArgs, log) // never returns
		return nil
	}
	return m.Run(ctx, args)
}
