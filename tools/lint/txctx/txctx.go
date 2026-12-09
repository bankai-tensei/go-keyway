// Package txctx defines an analyzer that reports an outer context used
// inside a transaction.
//
// Rule (docs/agents/transactions.md): inside the function passed to service.TxRunner.Run,
// use that function's own ctx parameter, never a context.Context from the
// enclosing scope.
//
// Why: the transaction travels on the ctx that Run passes to the function
// (pg.DB.Run puts the pgx.Tx on it). A repository call made with the outer
// ctx finds no transaction and runs on the pool, in its own implicit
// transaction: its write escapes the transaction, is not rolled back when
// the transaction fails, and is repeated (or kept) when Run retries. Nothing
// fails at compile time or in a single-request test, which is why this is
// checked here.
//
// Fix: name the parameter ctx so it shadows the outer one:
//
//	err := s.tx.Run(ctx, func(ctx context.Context) error {
//		cur, err := s.repo.Get(ctx, id) // the transaction's ctx
//		...
//	})
//
// What is reported: for every call of a method that is or implements
// TxRunner.Run (matched by signature, see tools/lint/internal/keyway) whose
// function argument is a func literal, every use inside that literal
// (nested closures included) of a variable or field of type
// context.Context declared outside it.
//
// Known false negatives: a context obtained by calling something inside
// the literal (t.Context(), context.Background() — the latter is forbidden
// in internal/ by forbidigo anyway), a context held in a variable of
// another type (a struct, any), and named functions passed to Run.
package txctx

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer reports outer contexts used inside the function passed to TxRunner.Run.
var Analyzer = &analysis.Analyzer{
	Name:     "txctx",
	Doc:      "reports a context.Context from the enclosing scope used inside the function passed to service.TxRunner.Run (docs/agents/transactions.md): the transaction travels on the function's own ctx parameter, so calls made with the outer ctx escape the transaction",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

func run(pass *analysis.Pass) (any, error) {
	ins := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	reported := map[token.Pos]bool{}
	ins.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		if !keyway.IsTxRunnerRun(keyway.Callee(pass.TypesInfo, call)) || len(call.Args) != 2 {
			return
		}
		lit, ok := ast.Unparen(call.Args[1]).(*ast.FuncLit)
		if !ok {
			return
		}
		hint := "use the closure's own ctx parameter"
		if params := lit.Type.Params.List; len(params) != 1 || len(params[0].Names) != 1 || params[0].Names[0].Name == "_" {
			hint = "name the closure's parameter ctx (func(ctx context.Context) error) and use it"
		}
		ast.Inspect(lit.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || reported[id.Pos()] {
				return true
			}
			v, ok := pass.TypesInfo.Uses[id].(*types.Var)
			if !ok || !keyway.IsContext(v.Type()) || (v.Pos() >= lit.Pos() && v.Pos() < lit.End()) {
				return true
			}
			reported[id.Pos()] = true
			pass.Reportf(id.Pos(), "txctx: %s is a context from outside the function passed to TxRunner.Run; %s: the transaction travels on it, and calls made with %s run outside the transaction (not rolled back, repeated on retry) (docs/agents/transactions.md)", id.Name, hint, id.Name)
			return true
		})
	})
	return nil, nil
}
