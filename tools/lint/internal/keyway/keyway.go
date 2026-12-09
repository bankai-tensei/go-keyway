// Package keyway identifies the application's types for the analyzers in
// tools/lint, by their types (go/types), not by identifier names.
//
// It never hard-codes the module path, so the analyzers keep working when
// someone copies this template and renames the module:
//
//   - A package is recognised by its path suffix ("internal/service",
//     "internal/domain", "internal/repository/pg"): PathIs.
//   - service.TxRunner and service.JobEnqueuer each have exactly one
//     method, and Go interfaces are structural, so "x is or implements
//     TxRunner" is the same as "x has a method
//     Run(context.Context, func(context.Context) error) error", and
//     likewise for Enqueue(context.Context, domain.JobPayload) error. The
//     analyzers therefore match the CALLED METHOD by its full signature
//     (IsTxRunnerRun, IsEnqueue). This works for calls through the
//     interface and on concrete implementations (pg.DB, service.NoTx,
//     jobqueue.SQS...), and in packages that do not import
//     internal/service at all (internal/repository/pg).
package keyway

import (
	"go/ast"
	"go/types"
	"regexp"
	"strings"

	"golang.org/x/tools/go/types/typeutil"
)

// PathIs reports whether the package path is "<anything>/suffix" (or
// exactly suffix): PathIs("github.com/x/y/internal/service",
// "internal/service") is true.
func PathIs(path, suffix string) bool {
	return path == suffix || strings.HasSuffix(path, "/"+suffix)
}

// IsNamed reports whether t (after aliases) is the named type pkgPath.name.
func IsNamed(t types.Type, pkgPath, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := n.Obj()
	return obj.Name() == name && obj.Pkg() != nil && obj.Pkg().Path() == pkgPath
}

// IsContext reports whether t is context.Context.
func IsContext(t types.Type) bool { return IsNamed(t, "context", "Context") }

func isError(t types.Type) bool {
	return types.Identical(t, types.Universe.Lookup("error").Type())
}

// IsTxFunc reports whether t is func(context.Context) error, the function
// type TxRunner.Run takes.
func IsTxFunc(t types.Type) bool {
	sig, ok := t.Underlying().(*types.Signature)
	return ok && !sig.Variadic() &&
		sig.Params().Len() == 1 && IsContext(sig.Params().At(0).Type()) &&
		sig.Results().Len() == 1 && isError(sig.Results().At(0).Type())
}

// IsTxRunnerRun reports whether fn is a method
// Run(context.Context, func(context.Context) error) error, i.e. the
// method of service.TxRunner or of a type that implements it.
func IsTxRunnerRun(fn *types.Func) bool {
	if fn == nil || fn.Name() != "Run" {
		return false
	}
	sig := fn.Type().(*types.Signature)
	return sig.Recv() != nil && !sig.Variadic() &&
		sig.Params().Len() == 2 && IsContext(sig.Params().At(0).Type()) && IsTxFunc(sig.Params().At(1).Type()) &&
		sig.Results().Len() == 1 && isError(sig.Results().At(0).Type())
}

// IsEnqueue reports whether fn is a method
// Enqueue(context.Context, domain.JobPayload) error, i.e. the method of
// service.JobEnqueuer or of a type that implements it. domain.JobPayload
// is the interface JobPayload of the package whose path ends in
// internal/domain.
func IsEnqueue(fn *types.Func) bool {
	if fn == nil || fn.Name() != "Enqueue" {
		return false
	}
	sig := fn.Type().(*types.Signature)
	if sig.Recv() == nil || sig.Variadic() || sig.Params().Len() != 2 || sig.Results().Len() != 1 {
		return false
	}
	p := types.Unalias(sig.Params().At(1).Type())
	n, ok := p.(*types.Named)
	return ok && IsContext(sig.Params().At(0).Type()) && isError(sig.Results().At(0).Type()) &&
		n.Obj().Name() == "JobPayload" && n.Obj().Pkg() != nil && PathIs(n.Obj().Pkg().Path(), "internal/domain")
}

// Callee returns the function or method a call refers to (for a call
// through an interface, the interface method), or nil for calls of
// function values, conversions and builtins. Generic instantiations are
// mapped to their origin.
func Callee(info *types.Info, call *ast.CallExpr) *types.Func {
	fn, _ := typeutil.Callee(info, call).(*types.Func)
	if fn == nil {
		return nil
	}
	return fn.Origin()
}

// FuncName formats fn for diagnostics as "pkg.F" or "(*pkg.T).M".
func FuncName(fn *types.Func) string {
	qual := func(p *types.Package) string { return p.Name() }
	sig := fn.Type().(*types.Signature)
	if recv := sig.Recv(); recv != nil {
		t := recv.Type()
		if _, isIface := t.Underlying().(*types.Interface); isIface {
			if n, ok := types.Unalias(t).(*types.Named); ok {
				return types.TypeString(n, qual) + "." + fn.Name()
			}
			return fn.Name()
		}
		return "(" + types.TypeString(t, qual) + ")." + fn.Name()
	}
	if fn.Pkg() == nil {
		return fn.Name()
	}
	return fn.Pkg().Name() + "." + fn.Name()
}

// IsTestFile reports whether filename is a _test.go file.
func IsTestFile(filename string) bool { return strings.HasSuffix(filename, "_test.go") }

// SnakeCase matches a snake_case name (JSON field names, job names).
var SnakeCase = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
