package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/handler/job"
	"github.com/bankai-tensei/go-keyway/internal/platform/awsclient"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgpool"
	"github.com/bankai-tensei/go-keyway/internal/repository/pg"
)

// stores holds one handle per backend, created once per process (outside
// the Lambda handler) and shared by every repository on that backend.
type stores struct {
	pgDB   *pg.DB
	dynamo ddb.DB
	aws    aws.Config // the process's single AWS SDK configuration
	close  func()
}

// newStores opens the stores. Connections are made lazily, on first use.
func newStores(ctx context.Context, pgCfg config.Postgres, dynamoCfg config.Dynamo, log *slog.Logger) (*stores, error) {
	pool, err := pgpool.New(ctx, pgCfg)
	if err != nil {
		return nil, err
	}
	awsCfg, err := awsclient.LoadConfig(ctx)
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &stores{
		pgDB:   pg.NewDB(pool, log),
		dynamo: awsclient.NewDynamo(awsCfg, dynamoCfg),
		aws:    awsCfg,
		close:  pool.Close,
	}, nil
}

// core is what every entrypoint that runs business logic shares: the
// services, and the job registry the enqueuer dispatches to (inline mode)
// or the worker consumes with.
type core struct {
	services handler.Deps
	jobs     *job.Registry
}

// newCore builds stores, the job enqueuer, the services and the job
// registry, in the order the construction cycle requires
// (enqueuer → registry → job handlers → services → enqueuer):
//
//  1. an empty job registry;
//  2. the enqueuer, which looks jobs up in the registry when called;
//  3. the services, given the enqueuer;
//  4. the job handlers, given the services, registered in the registry;
//  5. checks: registration errors, and (sqs) every job's queue URL.
func newCore(ctx context.Context, pgCfg config.Postgres, dynamoCfg config.Dynamo, jobsCfg config.Jobs, svcCfg config.Services, log *slog.Logger) (*core, Cleanup, error) {
	st, err := newStores(ctx, pgCfg, dynamoCfg, log)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func(context.Context) error {
		st.close()
		return nil
	}

	jobs := job.NewRegistry()
	enq, check, err := newJobEnqueuer(jobsCfg, st.aws, jobs, log)
	if err != nil {
		st.close()
		return nil, nil, err
	}
	services := newServices(st, enq, svcCfg, log)
	registerJobs(jobs, services)
	if err := jobs.Err(); err != nil {
		st.close()
		return nil, nil, fmt.Errorf("app: job registration: %w", err)
	}
	if err := check(jobs.Names()); err != nil {
		st.close()
		return nil, nil, fmt.Errorf("app: job queues: %w", err)
	}
	return &core{services: services, jobs: jobs}, cleanup, nil
}
