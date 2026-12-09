package resource

import (
	"fmt"
	"strings"
)

// Per-type rules. Every template prints field-dependent code through these
// methods, so each type is decided once (docs/agents/gen.md 「フィールド型の対応」 lists the mapping):
//
//	type    OpenAPI                          Go         Postgres       fixture (servicetest)        contract New                         contract Mutate
//	string  string, minLength 1, max 255     string     varchar(255)   "<name> n"                   "<name> n" + fixtureText             += " (edited)"
//	text    string                           string     text           "<name> n"                   "<name> n" + fixtureText             += " (edited)"
//	int     integer, int64                   int64      bigint         int64(n)                     n*10_000_000_000 + index             negated
//	bool    boolean                          bool       boolean        n%2 == 1                     n%4 < 2                              negated
//	time    string, date-time                time.Time  timestamptz    Start + n hours              fixtureTime(n) + 30 min              + fixtureStep
//	uuid    string, uuid                     uuid.UUID  uuid           SHA-1 UUID of "<name> n"     SHA-1 UUID of "<name> n"             SHA-1 UUID derived from it
//
// The service and HTTP tests take their fixtures from one generated
// builder, servicetest.<R>Input (internal/service/servicetest/<r>.go).
//
// Nullable (T?): not required, `nullable: true`, *T, no NOT NULL; fixtures
// are non-nil (new(value)) for odd n and nil for even n; Mutate flips nil ⇄
// non-nil (flipTime for times, flip otherwise).
//
// Reference (name:uuid:ref=<resources>): a uuid whose OpenAPI schema says
// what it references; its fixture is one of two IDs of the referenced
// resource that servicetest.Seed<R>Refs stores; the contract fixtures are
// those of uuid (the repositories do not check references).
//
// Read-only (name:type:readonly): `readOnly: true` in <R> and absent from
// <R>Input; stored like any other field (same column, attribute and
// contract fixtures). The generated initial value is ZeroValue, a
// placeholder that the TODO(gen resource) asks the developer to replace;
// servicetest.<R>ServerState changes a stored value with ChangeStmt and the
// service test checks that Update keeps it.

// BaseGoType is the Go type without the pointer.
func (f Field) BaseGoType() string {
	switch f.Type {
	case TypeInt:
		return "int64"
	case TypeBool:
		return "bool"
	case TypeTime:
		return "time.Time"
	case TypeUUID:
		return "uuid.UUID"
	default:
		return "string"
	}
}

// GoType is the Go type of the field in domain, service and api.
func (f Field) GoType() string {
	if f.Nullable {
		return "*" + f.BaseGoType()
	}
	return f.BaseGoType()
}

// SQLType is the column type with its constraint.
func (f Field) SQLType() string {
	t := map[Type]string{
		TypeString: "varchar(255)", TypeText: "text", TypeInt: "bigint",
		TypeBool: "boolean", TypeTime: "timestamptz", TypeUUID: "uuid",
	}[f.Type]
	if !f.Nullable {
		t += " NOT NULL"
	}
	return t
}

// Schema returns the OpenAPI property schema lines, each prefixed with indent.
func (f Field) Schema(indent string) string {
	var lines []string
	switch f.Type {
	case TypeString:
		lines = []string{"type: string", "minLength: 1", "maxLength: 255"}
	case TypeText:
		lines = []string{"type: string"}
	case TypeInt:
		lines = []string{"type: integer", "format: int64"}
	case TypeBool:
		lines = []string{"type: boolean"}
	case TypeTime:
		lines = []string{"type: string", "format: date-time"}
	case TypeUUID:
		lines = []string{"type: string", "format: uuid"}
	}
	if f.Nullable {
		lines = append(lines, "nullable: true")
	}
	if f.Target != nil {
		lines = append(lines, fmt.Sprintf("description: The ID of an existing %s (/%s/{id}).", f.Target.Human, f.Target.Plural))
	}
	return indent + strings.Join(lines, "\n"+indent)
}

// ResponseSchema is Schema for the <R> (response) schema: a read-only field
// is marked readOnly there, like id and created_at.
func (f Field) ResponseSchema(indent string) string {
	s := f.Schema(indent)
	if f.ReadOnly {
		s += "\n" + indent + "readOnly: true"
	}
	return s
}

// ZeroValue is the Go zero value of the field's type: the placeholder
// initial value of a read-only field.
func (f Field) ZeroValue() string {
	if f.Nullable {
		return "nil"
	}
	switch f.Type {
	case TypeInt:
		return "0"
	case TypeBool:
		return "false"
	case TypeTime:
		return "time.Time{}"
	case TypeUUID:
		return "uuid.Nil"
	default:
		return `""`
	}
}

// ChangeStmt changes the field of the domain value x to a different
// (normalized) value, whatever it was: the service test stores it through
// the repository, as a workflow would, and expects Update to keep it.
func (f Field) ChangeStmt(x string) string {
	v := x + "." + f.Go
	if f.Nullable {
		var nonNil string
		switch f.Type {
		case TypeInt:
			nonNil = "int64(7)"
		case TypeBool:
			nonNil = "true"
		case TypeTime:
			nonNil = "domain.NormalizeTime(Start.Add(7 * time.Hour))"
		case TypeUUID:
			nonNil = uuidOf(f.Name + " (changed)")
		default:
			nonNil = fmt.Sprintf("%q", f.Name+" (changed)")
		}
		return fmt.Sprintf("if %s == nil {\n\t\t%s = new(%s)\n\t} else {\n\t\t%s = nil\n\t}", v, v, nonNil, v)
	}
	switch f.Type {
	case TypeInt:
		return v + "++"
	case TypeBool:
		return v + " = !" + v
	case TypeTime:
		return v + " = " + v + ".Add(time.Hour)"
	case TypeUUID:
		return v + ` = uuid.NewSHA1(` + v + `, []byte("changed"))`
	default:
		return v + ` += " (changed)"`
	}
}

// Norm wraps expr (of the field's Go type) in time normalization if the
// field is a time.
func (f Field) Norm(expr string) string {
	switch {
	case f.Type != TypeTime:
		return expr
	case f.Nullable:
		return "domain.NormalizeTimePtr(" + expr + ")"
	default:
		return "domain.NormalizeTime(" + expr + ")"
	}
}

// uuidOf is a deterministic UUID for a fixture.
func uuidOf(format string, args ...any) string {
	if len(args) == 0 {
		return fmt.Sprintf("uuid.NewSHA1(uuid.NameSpaceURL, []byte(%q))", format)
	}
	return fmt.Sprintf("uuid.NewSHA1(uuid.NameSpaceURL, fmt.Appendf(nil, %q%s))", format, joinArgs(args))
}

func joinArgs(args []any) string {
	var b strings.Builder
	for _, a := range args {
		fmt.Fprintf(&b, ", %v", a)
	}
	return b.String()
}

// TestValue is the service and app test fixture for n (base type; not
// normalized, so the service's normalization is exercised).
func (f Field) TestValue() string {
	switch f.Type {
	case TypeInt:
		return "int64(n)"
	case TypeBool:
		return "n%2 == 1"
	case TypeTime:
		return "Start.Add(time.Duration(n) * time.Hour)"
	case TypeUUID:
		return uuidOf(f.Name+" %d", "n")
	default:
		return fmt.Sprintf("fmt.Sprintf(%q, n)", f.Name+" %d")
	}
}

// FixtureValue is the contract-test New value for n (base type, normalized).
func (f Field) FixtureValue() string {
	switch f.Type {
	case TypeInt:
		return fmt.Sprintf("int64(n)*10_000_000_000 + %d", f.Index)
	case TypeBool:
		return "n%4 < 2"
	case TypeTime:
		return "at.Add(30 * time.Minute)"
	case TypeUUID:
		return uuidOf(f.Name+" %d", "n")
	default:
		return fmt.Sprintf("fmt.Sprintf(%q, n) + fixtureText", f.Name+" %d")
	}
}

// MutateStmt is the contract-test Mutate statement for the field.
func (f Field) MutateStmt() string {
	x := "x." + f.Go
	if f.Nullable {
		var v string
		switch f.Type {
		case TypeTime:
			return x + " = flipTime(" + x + ", x.UpdatedAt)"
		case TypeInt:
			v = fmt.Sprintf("int64(-%d)", f.Index)
		case TypeBool:
			v = "true"
		case TypeUUID:
			v = uuidOf(f.Name + " (edited)")
		default:
			v = fmt.Sprintf("%q", f.Name+" (edited)")
		}
		return x + " = flip(" + x + ", " + v + ")"
	}
	switch f.Type {
	case TypeInt:
		return x + " = -" + x
	case TypeBool:
		return x + " = !" + x
	case TypeTime:
		return x + " = " + x + ".Add(fixtureStep)"
	case TypeUUID:
		return x + ` = uuid.NewSHA1(` + x + `, []byte("edited"))`
	default:
		return x + ` += " (edited)"`
	}
}

// Case is one row of the app test's invalid-request table.
type Case struct {
	Name   string
	Method string // http.MethodPost, ...
	Path   string // Go expression
	Body   string // Go expression
	Status string // http.StatusBadRequest, ...
	Field  string // problem errors[].field, "" for none
}

// InvalidCases are the HTTP validation cases of the app test. Schema
// violations are exercised on the first required client-writable field (or
// the first client-writable field if all are nullable), with a case that
// fits its type; every read-only field is rejected like an unknown one.
func (r *Resource) InvalidCases() []Case {
	input := r.InputFields()
	v := input[0]
	for _, f := range input {
		if f.Required() {
			v = f
			break
		}
	}
	coll := fmt.Sprintf("%q", "/"+r.Plural)
	ptr := "/" + v.Name
	wrong := "1"
	if v.Type == TypeInt {
		wrong = `"x"`
	}
	withWrong := fmt.Sprintf("with(valid, %q, %s)", v.Name, wrong)
	var cs []Case
	post := func(name, body, field string) {
		cs = append(cs, Case{name, "http.MethodPost", coll, body, "http.StatusBadRequest", field})
	}
	if v.Required() {
		post("missing required field", fmt.Sprintf("without(valid, %q)", v.Name), ptr)
	}
	switch v.Type {
	case TypeString:
		post("too long string", fmt.Sprintf("with(valid, %q, strings.Repeat(\"x\", 256))", v.Name), ptr)
	case TypeInt:
		post("not an integer", fmt.Sprintf("with(valid, %q, 1.5)", v.Name), ptr)
	case TypeTime:
		post("malformed date-time", fmt.Sprintf("with(valid, %q, \"not-a-time\")", v.Name), ptr)
	case TypeUUID:
		post("malformed uuid", fmt.Sprintf("with(valid, %q, \"not-a-uuid\")", v.Name), ptr)
	case TypeText, TypeBool:
	}
	post("wrong type", withWrong, ptr)
	post("unknown field", `with(valid, "id", servicetest.ID(1).String())`, "/id")
	for _, f := range r.ReadOnlyFields() {
		post("read-only field "+f.Name, fmt.Sprintf("with(valid, %q, nil)", f.Name), "/"+f.Name)
	}
	post("malformed JSON", "`{`", "")
	post("missing body", "nil", "")
	update := withWrong
	if v.Required() {
		update = fmt.Sprintf("without(valid, %q)", v.Name)
	}
	get := func(name, path string, status, field string) {
		cs = append(cs, Case{name, "http.MethodGet", path, "nil", status, field})
	}
	cs = append(cs, Case{"invalid update", "http.MethodPut", "path", update, "http.StatusBadRequest", ptr})
	// Valid RFC 3339 whose UTC year is 10000 or 0: the service rejects it
	// (domain.CheckTime) before anything is stored or looked up.
	for _, f := range input {
		if !f.IsTime() {
			continue
		}
		post(f.Name+" after year 9999", fmt.Sprintf("with(valid, %q, %q)", f.Name, "9999-12-31T23:59:59-23:59"), "/"+f.Name)
		cs = append(cs, Case{f.Name + " before year 1", "http.MethodPut", "path", fmt.Sprintf("with(valid, %q, %q)", f.Name, "0001-01-01T00:00:00+00:01"), "http.StatusBadRequest", "/" + f.Name})
	}
	// A well-formed ID that names no stored item: the service rejects it
	// (checkRefs) before the item being updated is looked up.
	for _, f := range r.RefFields() {
		body := fmt.Sprintf("with(valid, %q, servicetest.ID(999).String())", f.Name)
		post(f.Name+" names no "+f.Target.Human, body, "/"+f.Name)
		cs = append(cs, Case{f.Name + " names no " + f.Target.Human + " (update)", "http.MethodPut", "path", body, "http.StatusBadRequest", "/" + f.Name})
	}
	q := func(s string) string { return fmt.Sprintf("%q", "/"+r.Plural+s) }
	get("limit too small", q("?limit=0"), "http.StatusBadRequest", "limit")
	get("limit too large", q("?limit=101"), "http.StatusBadRequest", "limit")
	get("limit not a number", q("?limit=x"), "http.StatusBadRequest", "limit")
	get("malformed cursor", q("?cursor=not-a-cursor"), "http.StatusBadRequest", "cursor")
	get("malformed ID", q("/not-a-uuid"), "http.StatusBadRequest", "id")
	get("missing ID", "path", "http.StatusNotFound", "")
	return cs
}
