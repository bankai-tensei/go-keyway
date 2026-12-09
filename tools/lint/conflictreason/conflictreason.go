// Package conflictreason defines an analyzer that keeps conflict reasons
// constant.
//
// Rule (docs/agents/api.md 「409 の理由」): both arguments of domain.NewConflict(code,
// detail) are constants (string literals or constants).
//
// Why: internal/apperr writes a conflict reason's code and detail into the
// 409 response as they are. Everything else a client sees is fixed text or
// API vocabulary; a detail built at run time (fmt.Sprintf, err.Error(), a
// field of an entity) could carry internal error text, IDs of other
// tenants' data or SQL to the client. A constant is reviewed once where it
// is declared, and client code can rely on the code being stable.
//
// Fix: declare the reason once as a package-level variable with literal
// text and return (or wrap with %w) that variable:
//
//	var ErrNoCopyAvailable = domain.NewConflict("no_copy_available", "Every copy of this book is on loan.")
//
// Context for the logs goes into the wrapping error, not the reason:
// fmt.Errorf("lend book %s: %w", id, ErrNoCopyAvailable).
package conflictreason

import (
	"go/ast"

	"golang.org/x/tools/go/analysis"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer reports domain.NewConflict calls with a non-constant argument.
var Analyzer = &analysis.Analyzer{
	Name: "conflictreason",
	Doc:  "checks that domain.NewConflict(code, detail) is called with constants (docs/agents/api.md 「409 の理由」): a conflict reason is written to the client as it is, so it must not carry run-time text",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn := keyway.Callee(pass.TypesInfo, call)
			if fn == nil || fn.Name() != "NewConflict" || fn.Pkg() == nil || !keyway.PathIs(fn.Pkg().Path(), "internal/domain") {
				return true
			}
			for i, arg := range call.Args {
				if tv, ok := pass.TypesInfo.Types[arg]; ok && tv.Value != nil {
					continue
				}
				what := [...]string{"code", "detail"}[min(i, 1)]
				pass.Reportf(arg.Pos(), "conflictreason: the %s of domain.NewConflict must be a constant: it is written to the 409 response as it is, so run-time text (err.Error(), IDs, fmt.Sprintf) would reach the client. Declare the reason once with literal text (var ErrX = domain.NewConflict(\"x_y\", \"...\")) and put run-time context in a wrapping error instead: fmt.Errorf(\"...: %%w\", ErrX) (docs/agents/api.md 「409 の理由」)", what)
			}
			return true
		})
	}
	return nil, nil
}
