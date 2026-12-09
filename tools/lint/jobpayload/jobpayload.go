// Package jobpayload defines an analyzer that checks the shape of job
// payload types.
//
// Rule (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」, domain.JobPayload): a job payload carries IDs only.
// Every type in internal/domain that implements domain.JobPayload is a
// struct whose fields are all exported uuid.UUID fields with a snake_case
// JSON tag (`json:"note_id"`), and JobName has a value receiver.
//
// Why: delivery is at least once and may be late, so the handler must reload
// the current state by ID instead of trusting a copy of the data taken when
// the job was enqueued; IDs also keep payloads small and stable across
// deploys (a message queued before a deploy must decode after it). The JSON
// tag fixes the wire name: renaming the Go field must not change it. A
// pointer receiver on JobName makes the value type not a JobPayload, so
// Register and Enqueue of the value would not compile; the diagnostic
// explains why before the compiler error does.
//
// Fix: replace data fields with the ID of the entity the handler reloads,
// and declare JobName with a value receiver:
//
//	type IndexNoteJob struct {
//		NoteID uuid.UUID `json:"note_id"`
//	}
//
//	func (IndexNoteJob) JobName() string { return "index_note" }
//
// Outside internal/domain, every type that implements JobPayload (by value
// or pointer; structurally, so the package need not import domain) is
// reported: payloads belong in internal/domain/job_<name>.go, where the
// rules above are checked. Test files are skipped there (test doubles such
// as pingJob never reach a queue). This was chosen over sealing the
// interface with an unexported method because sealing would break the test
// doubles in four packages and change the generated payload template,
// while this changes the analyzer only.
//
// Not checked: that JobName returns a constant matching domain.JobNamePattern
// (job.Register reports that at startup, and TestJobsMatchInfra tests it).
package jobpayload

import (
	"go/ast"
	"go/types"
	"reflect"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/bankai-tensei/go-keyway/tools/lint/internal/keyway"
)

// Analyzer checks that job payload types in internal/domain carry IDs only.
var Analyzer = &analysis.Analyzer{
	Name: "jobpayload",
	Doc:  "checks that every domain.JobPayload type is a struct of exported uuid.UUID fields with snake_case JSON tags and a value-receiver JobName (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」): payloads carry IDs only and the handler reloads the current state",
	Run:  run,
}

const uuidPath = "github.com/google/uuid"

// jobPayloadIface is JobPayload's method set, built here so the check
// outside internal/domain works in packages that do not import domain
// (Go interfaces are structural).
var jobPayloadIface = func() *types.Interface {
	sig := types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(0, nil, "", types.Typ[types.String])), false)
	it := types.NewInterfaceType([]*types.Func{types.NewFunc(0, nil, "JobName", sig)}, nil)
	it.Complete()
	return it
}()

func run(pass *analysis.Pass) (any, error) {
	if !keyway.PathIs(pass.Pkg.Path(), "internal/domain") {
		reportOutsideDomain(pass)
		return nil, nil
	}
	obj, _ := pass.Pkg.Scope().Lookup("JobPayload").(*types.TypeName)
	if obj == nil {
		return nil, nil // no JobPayload (e.g. a renamed interface): nothing to check
	}
	iface, ok := obj.Type().Underlying().(*types.Interface)
	if !ok {
		return nil, nil
	}

	for _, f := range pass.Files {
		if keyway.IsTestFile(pass.Fset.File(f.Pos()).Name()) {
			continue
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				tn, ok := pass.TypesInfo.Defs[ts.Name].(*types.TypeName)
				if !ok || tn == obj || tn.IsAlias() {
					continue
				}
				checkType(pass, ts, tn, iface)
			}
		}
	}
	return nil, nil
}

func checkType(pass *analysis.Pass, ts *ast.TypeSpec, tn *types.TypeName, iface *types.Interface) {
	t := tn.Type()
	if _, isIface := t.Underlying().(*types.Interface); isIface {
		return
	}
	if !types.Implements(t, iface) {
		if types.Implements(types.NewPointer(t), iface) {
			pass.Reportf(ts.Name.Pos(), "jobpayload: %s implements domain.JobPayload only through a pointer receiver; declare func (%s) JobName() string with a value receiver so the job registry can ask a zero value for the name (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", tn.Name(), tn.Name())
		}
		return
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		pass.Reportf(ts.Name.Pos(), "jobpayload: job payload %s must be a struct of uuid.UUID fields, the IDs the handler reloads (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", tn.Name())
		return
	}
	astFields := map[*types.Var]ast.Node{}
	if sat, ok := ts.Type.(*ast.StructType); ok {
		for _, fl := range sat.Fields.List {
			for _, n := range fl.Names {
				if v, ok := pass.TypesInfo.Defs[n].(*types.Var); ok {
					astFields[v] = n
				}
			}
			if len(fl.Names) == 0 {
				if v, ok := pass.TypesInfo.Defs[embeddedIdent(fl.Type)].(*types.Var); ok {
					astFields[v] = fl
				}
			}
		}
	}
	for i := range st.NumFields() {
		fv := st.Field(i)
		var node ast.Node = ts.Name
		if n, ok := astFields[fv]; ok {
			node = n
		}
		switch {
		case fv.Embedded():
			pass.Reportf(node.Pos(), "jobpayload: job payload %s embeds %s; list the IDs as named uuid.UUID fields (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", tn.Name(), fv.Name())
		case !fv.Exported():
			pass.Reportf(node.Pos(), "jobpayload: field %s of job payload %s is unexported, so it is not encoded; export it (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", fv.Name(), tn.Name())
		case !keyway.IsNamed(fv.Type(), uuidPath, "UUID"):
			pass.Reportf(node.Pos(), "jobpayload: field %s of job payload %s has type %s; payloads carry IDs only (uuid.UUID): the handler reloads the current state by ID, since a job may run late or twice (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", fv.Name(), tn.Name(), types.TypeString(fv.Type(), func(p *types.Package) string { return p.Name() }))
		default:
			name, _, _ := strings.Cut(reflect.StructTag(st.Tag(i)).Get("json"), ",")
			if !keyway.SnakeCase.MatchString(name) {
				pass.Reportf(node.Pos(), "jobpayload: field %s of job payload %s needs a snake_case JSON tag, e.g. `json:\"note_id\"`: the tag is the wire name, so renaming the Go field must not change it (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", fv.Name(), tn.Name())
			}
		}
	}
}

// reportOutsideDomain reports every type declared outside internal/domain
// (test files excepted: test doubles never reach a queue) that implements
// JobPayload, by value or by pointer. The shape rules are checked in
// internal/domain only, so a payload declared elsewhere would escape them.
func reportOutsideDomain(pass *analysis.Pass) {
	for _, f := range pass.Files {
		if keyway.IsTestFile(pass.Fset.File(f.Pos()).Name()) {
			continue
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				tn, ok := pass.TypesInfo.Defs[ts.Name].(*types.TypeName)
				if !ok || tn.IsAlias() {
					continue
				}
				t := tn.Type()
				if _, isIface := t.Underlying().(*types.Interface); isIface {
					continue
				}
				if types.Implements(t, jobPayloadIface) || types.Implements(types.NewPointer(t), jobPayloadIface) {
					pass.Reportf(ts.Name.Pos(), "jobpayload: %s implements domain.JobPayload outside internal/domain; declare job payloads in internal/domain/job_<name>.go (go run ./tools/gen job), where their shape is checked (docs/agents/jobs-cron.md 「ペイロードとハンドラの規則」)", tn.Name())
				}
			}
		}
	}
}

// embeddedIdent returns the type name identifier of an embedded field.
func embeddedIdent(e ast.Expr) *ast.Ident {
	switch e := e.(type) {
	case *ast.StarExpr:
		return embeddedIdent(e.X)
	case *ast.SelectorExpr:
		return e.Sel
	case *ast.Ident:
		return e
	case *ast.IndexExpr:
		return embeddedIdent(e.X)
	}
	return nil
}
