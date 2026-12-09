// Command cron runs scheduled tasks: in Lambda, as the function EventBridge
// Scheduler invokes with {"cron":"<name>","scheduled_time":"..."}
// (lambdaevent.StartScheduler). Outside Lambda it runs one cron now:
//
//	go run ./cmd/cron <name>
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

var errUsage = errors.New("usage: go run ./cmd/cron <name>  (runs that cron once, now; the names are registered in internal/app/cron.go)")

func main() {
	if err := run(os.Args[1:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "cron:", err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	inLambda := lambdaevent.InLambda()
	if !inLambda && len(args) != 1 {
		return errUsage
	}
	cfg, err := config.LoadCron()
	if err != nil {
		return err
	}
	log := logger.New(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dispatch, cleanup, err := app.NewCron(ctx, cfg, log)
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
		lambdaevent.StartScheduler(dispatch, log) // never returns
		return nil
	}
	return lambdaevent.NewSchedulerHandler(dispatch, log).Run(ctx, args[0], time.Now())
}
