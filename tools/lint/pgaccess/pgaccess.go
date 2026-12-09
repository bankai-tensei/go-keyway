// Package pgaccess defines an analyzer that keeps raw database handles
// inside internal/repository/pg/tx.go.
//
// Rule (docs/agents/transactions.md): Postgres repository methods reach the database only
// through r.db.do / r.db.doAffecting, never through the pool or a
// transaction directly.
//
// Why: do and doAffecting are what make a repository call correct on Aurora
// DSQL: they use the transaction that TxRunner.Run put on the context (so the
// call takes part in it), retry SQLSTATE 40001 when there is none, and map
// errors to domain errors in one place (mapError). A method that calls
// r.db.pool.Query(...) compiles, passes a single-request test, and silently
// runs outside the caller's transaction without retries.
//
// Fix: write the method as
//
//	return r.db.do(ctx, "<resources>.<op>", func(q Querier) error {
//		return pggen.New(q).<Query>(ctx, ...)
//	})
//
// What is reported: in the package whose path ends in
// internal/repository/pg, in every non-test file except the one that
// declares type DB (tx.go), any mention of the types *pgxpool.Pool,
// pgxpool.Conn, pgx.Tx or pgx.Conn (in a declaration, conversion or type
// assertion), and any use or definition of a variable, field or parameter
// of one of those types (r.db.pool, a tx obtained from txFrom, ...).
// Test files are not checked: the tests of tx.go legitimately inspect the
// pool and the transaction.
//
// If the package exists but no file declares a struct type DB with a
// *pgxpool.Pool field, the analyzer fails instead of passing silently:
// update this package together with tx.go.
//
// Known false negatives: a method that bypasses do by some route that
// never names these types (none exists in pgx's public API: every way to
// run SQL needs a pool, connection or transaction value).
package pgaccess

import (
	"fmt"
	"go/ast"
	"go/types"
	"path/filepath"
	"regexp"

	"golang.org/x/tools/go/analysis"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer reports raw pgx handles used outside tx.go in internal/repository/pg.
var Analyzer = &analysis.Analyzer{
	Name: "pgaccess",
	Doc:  "reports *pgxpool.Pool / pgx.Tx / pgx.Conn used in internal/repository/pg outside the file that declares DB (docs/agents/transactions.md): repository methods go through r.db.do / r.db.doAffecting, which join the context's transaction, retry 40001 and map errors",
	Run:  run,
}

const pkgSuffix = "internal/repository/pg"

var (
	pgxPath     = regexp.MustCompile(`^github\.com/jackc/pgx(/v[0-9]+)?$`)
	pgxpoolPath = regexp.MustCompile(`^github\.com/jackc/pgx(/v[0-9]+)?/pgxpool$`)
)

// rawHandle reports whether t is (a pointer to) a pgx handle that can run
// SQL by itself, and names it.
func rawHandle(t types.Type) (string, bool) {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return "", false
	}
	path, name := n.Obj().Pkg().Path(), n.Obj().Name()
	switch {
	case pgxpoolPath.MatchString(path) && (name == "Pool" || name == "Conn"):
		return "pgxpool." + name, true
	case pgxPath.MatchString(path) && (name == "Tx" || name == "Conn"):
		return "pgx." + name, true
	}
	return "", false
}

func run(pass *analysis.Pass) (any, error) {
	if !keyway.PathIs(pass.Pkg.Path(), pkgSuffix) {
		return nil, nil
	}
	dbFile := ""
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || ts.Name.Name != "DB" {
				return true
			}
			if st, ok := pass.TypesInfo.Defs[ts.Name].Type().Underlying().(*types.Struct); ok {
				for i := range st.NumFields() {
					if name, ok := rawHandle(st.Field(i).Type()); ok && name == "pgxpool.Pool" {
						dbFile = pass.Fset.File(f.Pos()).Name()
					}
				}
			}
			return false
		})
	}
	if dbFile == "" {
		return nil, fmt.Errorf("pgaccess: package %s has no struct type DB with a *pgxpool.Pool field; tools/lint/pgaccess must be updated together with tx.go", pass.Pkg.Path())
	}

	for _, f := range pass.Files {
		name := pass.Fset.File(f.Pos()).Name()
		if name == dbFile || keyway.IsTestFile(name) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			obj := pass.TypesInfo.Uses[id]
			if obj == nil {
				obj = pass.TypesInfo.Defs[id]
			}
			var handle string
			switch obj := obj.(type) {
			case *types.TypeName:
				handle, ok = rawHandle(obj.Type())
			case *types.Var:
				handle, ok = rawHandle(obj.Type())
			default:
				ok = false
			}
			if ok {
				pass.Reportf(id.Pos(), "pgaccess: %s (%s) used outside %s: repository methods reach the database only through r.db.do / r.db.doAffecting, which join the transaction on ctx, retry SQLSTATE 40001 and map errors to domain errors (docs/agents/transactions.md)", id.Name, handle, filepath.Base(dbFile))
			}
			return true
		})
	}
	return nil, nil
}
