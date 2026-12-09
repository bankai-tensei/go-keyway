//go:build contract

package pg

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// Write skew (docs/agents/transactions.md 「書き込みスキュー」): two transactions read the same rows, decide
// from what they read, and write *different* rows. REPEATABLE READ (and
// DSQL's optimistic concurrency) only detects two writes to the same row,
// so both commit and together break a rule that each one checked. The fix
// is to make both write a row they share: the parent of the rows the rule
// is about.
//
// The rule here: parent 1 has at most one child. Scratch tables, not
// resources (no migration), like tx_counter.
const (
	skewParent = "tx_skew_parent"
	skewChild  = "tx_skew_child"
)

var errParentFull = errors.New("parent already has a child")

func setupSkew(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS ` + skewParent + ` (id integer PRIMARY KEY, version bigint NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS ` + skewChild + ` (id integer PRIMARY KEY, parent_id integer NOT NULL)`,
	} {
		if _, err := testPool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{skewChild, skewParent} {
		if err := resetTable(table)(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO `+skewParent+` (id, version) VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
}

// parentWrite is what each transaction writes to the parent row before it
// adds its child.
type parentWrite int

const (
	// noParentWrite: nothing (the anomaly).
	noParentWrite parentWrite = iota
	// bumpVersion: UPDATE … SET version = version + 1 (a workflow column).
	bumpVersion
	// rewriteUnchanged: write the parent row back with the values the
	// transaction read, as the generated repository Update does when a
	// service passes it the row it got (no workflow column).
	rewriteUnchanged
)

// addChildConcurrently runs two transactions that each check the rule and
// add a child. Both read before either writes (the barrier, first attempt
// only). Each writes the parent row as parent says before adding its
// child. It returns each Run's error and fn call count, and the number of
// children at the end.
func addChildConcurrently(t *testing.T, parent parentWrite) (errs [2]error, calls [2]int32, children int64) {
	t.Helper()
	ctx := t.Context()
	var bothRead, done sync.WaitGroup
	var attempts [2]atomic.Int32
	bothRead.Add(2)
	done.Add(2)
	for i := range 2 {
		go func() {
			defer done.Done()
			errs[i] = testDB.Run(ctx, func(ctx context.Context) error {
				attempt := attempts[i].Add(1)
				return testDB.do(ctx, "skew.add_child", func(q Querier) error {
					var n, version int64
					if err := q.QueryRow(ctx, `SELECT count(*) FROM `+skewChild+` WHERE parent_id = 1`).Scan(&n); err != nil {
						return err
					}
					if err := q.QueryRow(ctx, `SELECT version FROM `+skewParent+` WHERE id = 1`).Scan(&version); err != nil {
						return err
					}
					if attempt == 1 {
						bothRead.Done()
						bothRead.Wait()
					}
					if n >= 1 {
						return errParentFull
					}
					switch parent {
					case noParentWrite:
					case bumpVersion:
						if _, err := q.Exec(ctx, `UPDATE `+skewParent+` SET version = version + 1 WHERE id = 1`); err != nil {
							return err
						}
					case rewriteUnchanged:
						if _, err := q.Exec(ctx, `UPDATE `+skewParent+` SET version = $1 WHERE id = 1`, version); err != nil {
							return err
						}
					}
					_, err := q.Exec(ctx, `INSERT INTO `+skewChild+` (id, parent_id) VALUES ($1, 1)`, i+1)
					return err
				})
			})
		}()
	}
	done.Wait()
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM `+skewChild+` WHERE parent_id = 1`).Scan(&children); err != nil {
		t.Fatal(err)
	}
	return errs, [2]int32{attempts[0].Load(), attempts[1].Load()}, children
}

// TestWriteSkewAnomaly shows the hole: each transaction counted 0 children
// and added one; they wrote different rows, so neither got 40001 and the
// parent ends with two children.
func TestWriteSkewAnomaly(t *testing.T) {
	setupSkew(t)
	errs, calls, children := addChildConcurrently(t, noParentWrite)
	for i, err := range errs {
		if err != nil {
			t.Errorf("Run %d = %v, want nil (nothing conflicts without a shared row)", i, err)
		}
	}
	if calls != [2]int32{1, 1} {
		t.Errorf("fn calls = %v, want 1 each (no retry)", calls)
	}
	if children != 2 {
		t.Errorf("children = %d, want 2: the anomaly this test documents did not happen (if the isolation level changed, revisit docs/agents/transactions.md 「書き込みスキュー」)", children)
	}
}

// TestWriteSkewFixedByWritingTheParent: both transactions also update the
// parent row, so the second writer gets 40001, Run retries it, the retry
// counts the first transaction's child and refuses. One child.
func TestWriteSkewFixedByWritingTheParent(t *testing.T) {
	setupSkew(t)
	errs, calls, children := addChildConcurrently(t, bumpVersion)
	assertOneChild(t, errs, calls, children)
}

// TestWriteSkewFixedByRewritingTheParentUnchanged: the parent row has no
// column for the workflow, so each transaction writes it back with the
// values it read. Postgres does not skip an UPDATE that changes nothing:
// it writes a new row version, so the second writer still gets 40001, as
// above. This is what a service gets from the generated repository Update
// called with the row it just read (docs/agents/transactions.md 「書き込みスキュー」).
func TestWriteSkewFixedByRewritingTheParentUnchanged(t *testing.T) {
	setupSkew(t)
	errs, calls, children := addChildConcurrently(t, rewriteUnchanged)
	assertOneChild(t, errs, calls, children)
}

// assertOneChild: one transaction added its child; the other got 40001,
// was retried, counted that child and refused.
func assertOneChild(t *testing.T, errs [2]error, calls [2]int32, children int64) {
	t.Helper()
	if children != 1 {
		t.Errorf("children = %d, want 1", children)
	}
	var ok, full int
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
			if calls[i] != 1 {
				t.Errorf("winner ran fn %d times, want 1", calls[i])
			}
		case errors.Is(err, errParentFull):
			full++
			if calls[i] < 2 {
				t.Errorf("loser ran fn %d times, want at least 2 (40001, then the retry that sees the child)", calls[i])
			}
		default:
			t.Errorf("Run %d = %v, want nil or errParentFull", i, err)
		}
	}
	if ok != 1 || full != 1 {
		t.Errorf("results = %v, want one success and one errParentFull", errs)
	}
}
