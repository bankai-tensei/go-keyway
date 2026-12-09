package pgmigrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
)

// Aurora DSQL builds every index with an asynchronous job (CREATE INDEX
// ASYNC, which the driver substitutes for CREATE INDEX). buildIndexAsync
// starts the job and waits for it; the database side is behind
// asyncIndexer so the decisions are unit-tested without a cluster
// (asyncindex_test.go).
//
// Verified on DSQL (2026-12-03 deploy): CREATE INDEX ASYNC returns one row
// with the job id, and CALL sys.wait_for_job($1) waits for it (17 s for
// migration 000003).
//
// Also verified on DSQL (second deploy, same day): indexState's catalog
// query (pg_index.indisvalid through pg_class / pg_namespace) reads a
// finished index as valid.
//
// UNVERIFIED on DSQL: whether an index whose async job is still running
// reads as not valid. If the query fails, the state counts as unknown and
// the run fails with instructions; it is never taken as success
// (docs/decisions/0001-verified-facts.md).

// asyncIndexer is the database side of an async index build.
type asyncIndexer interface {
	// createAsync runs the CREATE INDEX ASYNC statement. started is false
	// when the index already existed (IF NOT EXISTS: no job, no job id).
	createAsync(ctx context.Context, sql string) (jobID string, started bool, err error)
	// waitForJob blocks until the job ends; an error means it failed (or
	// ctx ended first).
	waitForJob(ctx context.Context, jobID string) error
	// indexState reads whether the index exists and is valid (usable).
	indexState(ctx context.Context, index string) (exists, valid bool, err error)
	// dropIndex drops the index if it exists.
	dropIndex(ctx context.Context, index string) error
}

// asyncWait bounds the waits of buildIndexAsync.
type asyncWait struct {
	// Reserve is kept free before the context's deadline (the Lambda
	// timeout of the migrate function), so the run returns a clear error
	// instead of being killed mid-wait.
	Reserve time.Duration
	// Max bounds the wait when the context has no deadline (a local run).
	Max time.Duration
	// Poll is the interval between index-state reads.
	Poll time.Duration
}

var defaultAsyncWait = asyncWait{Reserve: 30 * time.Second, Max: 30 * time.Minute, Poll: 5 * time.Second}

// waitContext returns ctx bounded to its own deadline minus w.Reserve, or
// to w.Max when ctx has none.
func (w asyncWait) waitContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(ctx, deadline.Add(-w.Reserve))
	}
	return context.WithTimeout(ctx, w.Max)
}

// buildIndexAsync runs a CREATE INDEX ASYNC (sql) for index and returns
// only once the index is known to be valid:
//
//   - a new job: wait for it. A failed job leaves an INVALID index that IF
//     NOT EXISTS would skip on the next run, so it is dropped. A job still
//     running when the wait runs out is left alone (it continues on the
//     cluster) and the run fails; the version stays dirty.
//   - no job (the index exists, typically because an earlier run was
//     killed while waiting and this is the dirty recovery): read the
//     index's state until it is valid. Still invalid when the wait runs
//     out, or a state that cannot be read, is an error with instructions,
//     never a silent success.
func buildIndexAsync(ctx context.Context, ix asyncIndexer, sql, index string, log *slog.Logger, w asyncWait) error {
	jobID, started, err := ix.createAsync(ctx, sql)
	if err != nil {
		return fmt.Errorf("pgmigrate: %w", err)
	}
	wctx, cancel := w.waitContext(ctx)
	defer cancel()
	if started {
		log.InfoContext(ctx, "waiting for async index job", slog.String("index", index), slog.String("job_id", jobID))
		werr := ix.waitForJob(wctx, jobID)
		switch {
		case werr == nil:
			return nil
		case ctx.Err() != nil:
			return fmt.Errorf("pgmigrate: waiting for async index job %s for %s: %w", jobID, index, werr)
		case wctx.Err() != nil:
			return fmt.Errorf("pgmigrate: async index job %s for %s is still running after waiting %s (the job continues on the cluster); "+
				"run `migrate up` again later: it waits for the index to become valid", jobID, index, waitedFor(wctx, w))
		}
		if derr := ix.dropIndex(ctx, index); derr != nil {
			return fmt.Errorf("pgmigrate: async index job %s for %s failed: %w; dropping the invalid index also failed: %w", jobID, index, werr, derr)
		}
		return fmt.Errorf("pgmigrate: async index job %s for %s failed and the invalid index was dropped; fix the migration (or the data) and run `migrate up` again: %w", jobID, index, werr)
	}

	log.InfoContext(ctx, "index already exists, no async job started; checking that it is valid", slog.String("index", index))
	manual := fmt.Sprintf("if it is not valid, drop it (`DROP INDEX IF EXISTS %s`) and run `migrate up` again", index)
	for {
		exists, valid, err := ix.indexState(wctx, index)
		switch {
		case err != nil && ctx.Err() == nil && wctx.Err() != nil:
			// The wait ran out during the read: report it as such below.
		case err != nil:
			return fmt.Errorf("pgmigrate: index %s already exists (an earlier run may have been interrupted while it was built) "+
				"but its state could not be read: %w. Check the index on the cluster; %s", index, err, manual)
		case !exists:
			return fmt.Errorf("pgmigrate: index %s was reported to exist but is gone; run `migrate up` again", index)
		case valid:
			log.InfoContext(ctx, "existing index is valid", slog.String("index", index))
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pgmigrate: waiting for index %s to become valid: %w", index, ctx.Err())
		case <-wctx.Done():
			return fmt.Errorf("pgmigrate: index %s exists but is still not valid after waiting %s: an async build started by an earlier, "+
				"interrupted run may still be running, or it failed. Run `migrate up` again later; %s", index, waitedFor(wctx, w), manual)
		case <-time.After(w.Poll):
		}
	}
}

// waitedFor describes the bound of a wait for an error message.
func waitedFor(wctx context.Context, w asyncWait) string {
	if deadline, ok := wctx.Deadline(); ok {
		return fmt.Sprintf("until %s (%s before the invocation deadline)", deadline.UTC().Format(time.RFC3339), w.Reserve)
	}
	return w.Max.String()
}

// dsqlIndexer is the asyncIndexer of a driver.
type dsqlIndexer struct{ d *driver }

func (x dsqlIndexer) createAsync(ctx context.Context, sql string) (string, bool, error) {
	var jobID *string
	err := pgretry.Do(ctx, x.d.opts.Retry, func(int) error {
		// Simple protocol: one statement, one implicit transaction.
		return x.d.pool.QueryRow(ctx, sql, pgx.QueryExecModeSimpleProtocol).Scan(&jobID)
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && jobID == nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return *jobID, true, nil
}

// waitForJob calls sys.wait_for_job outside any transaction.
func (x dsqlIndexer) waitForJob(ctx context.Context, jobID string) error {
	rows, err := x.d.pool.Query(ctx, `CALL sys.wait_for_job($1)`, jobID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return err
		}
		for _, v := range vals {
			if ok, isBool := v.(bool); isBool && !ok {
				return errors.New("sys.wait_for_job reported failure")
			}
		}
	}
	return rows.Err()
}

// indexState reads pg_index.indisvalid for index in the current schema
// (what is and is not verified on DSQL: the top of this file).
func (x dsqlIndexer) indexState(ctx context.Context, index string) (bool, bool, error) {
	var valid bool
	err := pgretry.Do(ctx, x.d.opts.Retry, func(int) error {
		return x.d.pool.QueryRow(ctx,
			`SELECT i.indisvalid FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relname = $1 AND n.nspname = current_schema()`,
			index).Scan(&valid)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, valid, nil
}

func (x dsqlIndexer) dropIndex(ctx context.Context, index string) error {
	return x.d.exec(ctx, `DROP INDEX IF EXISTS `+index)
}
