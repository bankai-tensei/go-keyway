// Package txenqueue defines an analyzer that reports jobs enqueued inside a
// transaction.
//
// Rule (docs/agents/jobs-cron.md 「投入」): never call service.JobEnqueuer.Enqueue inside
// the function passed to service.TxRunner.Run.
//
// Why: Run re-runs that function from the start when the transaction hits
// an optimistic-concurrency conflict (SQLSTATE 40001 on Aurora DSQL), so a
// job enqueued inside it is sent once per attempt, including attempts that
// were rolled back.
//
// Fix: keep the result in a variable, and call Enqueue after Run has
// returned nil:
//
//	var item domain.Note
//	if err := s.tx.Run(ctx, func(ctx context.Context) error { ...; item = x; return nil }); err != nil {
//		return domain.Note{}, err
//	}
//	if err := s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: item.ID}); err != nil { ... }
//
// What is reported, for every call of a method that is or implements
// TxRunner.Run (matched by signature, see tools/lint/internal/keyway):
//
//   - an Enqueue call anywhere inside the func literal passed to Run,
//     including nested closures, defer and go statements;
//   - inside that literal, a call of a function or method that enqueues:
//     one whose body calls Enqueue, or calls (statically) another function
//     that does, transitively and across packages (analysis facts). A
//     method like NoteService.Create, which enqueues after its own Run,
//     counts: calling it inside another Run joins the outer transaction,
//     so the outer retry would send its job again;
//   - a named function or method value passed to Run that enqueues.
//
// Also reported, anywhere: `_ = x.Enqueue(...)`, which discards the error
// (errcheck reports a bare `x.Enqueue(...)` statement, but not an explicit
// blank assignment). Not reported: the error stored in a variable that is
// then ignored.
//
// Known false negatives: calls through function values or interfaces other
// than Enqueue itself are not followed (only static calls are); a helper's
// Enqueue that sits inside a func literal of the helper (rather than its
// body) does not make the helper "enqueue"; an Enqueue method value
// (jobs.Enqueue passed around without being called) is not tracked.
package txenqueue

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer reports Enqueue calls inside the function passed to TxRunner.Run.
var Analyzer = &analysis.Analyzer{
	Name:      "txenqueue",
	Doc:       "reports service.JobEnqueuer.Enqueue called inside the function passed to service.TxRunner.Run (docs/agents/jobs-cron.md 「投入」): Run retries that function, so the job would be sent once per attempt; call Enqueue after Run returns successfully",
	Requires:  []*analysis.Analyzer{inspect.Analyzer},
	FactTypes: []analysis.Fact{new(enqueuesFact)},
	Run:       run,
}

// enqueuesFact marks a function whose execution calls Enqueue. Chain is the
// call chain from the function to Enqueue, e.g.
// "service.touch → service.notify → service.JobEnqueuer.Enqueue".
type enqueuesFact struct{ Chain string }

func (*enqueuesFact) AFact()           {}
func (f *enqueuesFact) String() string { return "enqueues: " + f.Chain }

const why = "Run re-runs that function on a serialization conflict (SQLSTATE 40001), so the job would be sent once per attempt, including rolled-back ones"

func run(pass *analysis.Pass) (any, error) {
	ins := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)

	// 1. Which functions of this package enqueue (directly or through
	// other functions)? Fixed point over the package's declarations.
	type decl struct {
		fn   *types.Func
		body *ast.BlockStmt
	}
	var decls []decl // in source order, so diagnostics are deterministic
	ins.Preorder([]ast.Node{(*ast.FuncDecl)(nil)}, func(n ast.Node) {
		d := n.(*ast.FuncDecl)
		if fn, ok := pass.TypesInfo.Defs[d.Name].(*types.Func); ok && d.Body != nil {
			decls = append(decls, decl{fn, d.Body})
		}
	})
	chains := map[*types.Func]string{} // local function → its call chain to Enqueue
	// chainOf returns the call chain from fn to Enqueue, if fn enqueues.
	chainOf := func(fn *types.Func) (string, bool) {
		if fn == nil {
			return "", false
		}
		if keyway.IsEnqueue(fn) {
			return keyway.FuncName(fn), true
		}
		if c, ok := chains[fn]; ok {
			return c, true
		}
		if fn.Pkg() != pass.Pkg {
			var f enqueuesFact
			if pass.ImportObjectFact(fn, &f) {
				return f.Chain, true
			}
		}
		return "", false
	}
	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			fn := d.fn
			if _, done := chains[fn]; done {
				continue
			}
			ast.Inspect(d.body, func(n ast.Node) bool {
				if _, done := chains[fn]; done {
					return false
				}
				switch n := n.(type) {
				case *ast.FuncLit:
					return false // only the function's own body counts
				case *ast.CallExpr:
					callee := keyway.Callee(pass.TypesInfo, n)
					if callee == fn {
						return true
					}
					if c, ok := chainOf(callee); ok {
						chains[fn] = keyway.FuncName(fn) + " → " + c
						changed = true
						return false
					}
				}
				return true
			})
		}
	}
	for _, d := range decls {
		if c, ok := chains[d.fn]; ok {
			pass.ExportObjectFact(d.fn, &enqueuesFact{Chain: c})
		}
	}

	// 2. `_ = x.Enqueue(...)`: errcheck reports a bare Enqueue statement
	// but not an explicit blank assignment.
	ins.Preorder([]ast.Node{(*ast.AssignStmt)(nil)}, func(n ast.Node) {
		as := n.(*ast.AssignStmt)
		if len(as.Lhs) != len(as.Rhs) {
			return
		}
		for i, rhs := range as.Rhs {
			id, ok := as.Lhs[i].(*ast.Ident)
			call, isCall := ast.Unparen(rhs).(*ast.CallExpr)
			if ok && id.Name == "_" && isCall && keyway.IsEnqueue(keyway.Callee(pass.TypesInfo, call)) {
				pass.Reportf(call.Pos(), "txenqueue: the error of Enqueue is discarded, so a job that was never sent goes unnoticed; return it (or log it at ERROR where a request must not fail because of it) (docs/agents/jobs-cron.md 「投入」)")
			}
		}
	})

	// 3. Check every TxRunner.Run call.
	reported := map[token.Pos]bool{}
	report := func(pos token.Pos, format string, args ...any) {
		if !reported[pos] {
			reported[pos] = true
			pass.Reportf(pos, format, args...)
		}
	}
	ins.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		if !keyway.IsTxRunnerRun(keyway.Callee(pass.TypesInfo, call)) || len(call.Args) != 2 {
			return
		}
		switch fnArg := ast.Unparen(call.Args[1]).(type) {
		case *ast.FuncLit:
			ast.Inspect(fnArg.Body, func(n ast.Node) bool {
				inner, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := keyway.Callee(pass.TypesInfo, inner)
				if keyway.IsEnqueue(callee) {
					report(inner.Pos(), "txenqueue: Enqueue inside the function passed to TxRunner.Run: %s; call Enqueue after Run returns successfully (docs/agents/jobs-cron.md 「投入」)", why)
				} else if c, ok := chainOf(callee); ok {
					report(inner.Pos(), "txenqueue: %s, called inside the function passed to TxRunner.Run, enqueues a job (%s): %s; call it after Run returns successfully (docs/agents/jobs-cron.md 「投入」)", keyway.FuncName(callee), c, why)
				}
				return true
			})
		case *ast.Ident, *ast.SelectorExpr:
			fn := funcValue(pass.TypesInfo, fnArg)
			if c, ok := chainOf(fn); ok {
				report(fnArg.Pos(), "txenqueue: %s is passed to TxRunner.Run but enqueues a job (%s): %s; call Enqueue after Run returns successfully (docs/agents/jobs-cron.md 「投入」)", keyway.FuncName(fn), c, why)
			}
		}
	})
	return nil, nil
}

// funcValue returns the function or method that a function-valued
// expression (F, pkg.F, x.M) names, or nil.
func funcValue(info *types.Info, e ast.Expr) *types.Func {
	var id *ast.Ident
	switch e := e.(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	}
	fn, _ := info.Uses[id].(*types.Func)
	if fn == nil {
		return nil
	}
	return fn.Origin()
}
