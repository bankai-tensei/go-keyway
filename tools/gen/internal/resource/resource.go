// Package resource implements `gen resource`: a CRUD resource on Postgres
// or DynamoDB, generated from the same templates the hand-written samples
// (notes on pg, bookmarks on dynamo) follow line for line.
//
// New validates the name and the field list; Build computes the complete
// plan (every file's content) without writing anything and checks that it
// can be applied; plan.Apply writes it.
package resource

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
)

// Store is where a resource is stored.
type Store string

// Stores.
const (
	StorePG     Store = "pg"
	StoreDynamo Store = "dynamo"
)

// Type is a field type of --fields.
type Type string

// Field types (docs/agents/gen.md 「命名規約」「フィールド型の対応」).
const (
	TypeString Type = "string"
	TypeText   Type = "text"
	TypeInt    Type = "int"
	TypeBool   Type = "bool"
	TypeTime   Type = "time"
	TypeUUID   Type = "uuid"
)

var types = []Type{TypeString, TypeText, TypeInt, TypeBool, TypeTime, TypeUUID}

// Field is one field of --fields.
type Field struct {
	Name     string // snake_case: JSON property, column, attribute
	Go       string // Go field name (names.Go)
	Type     Type
	Nullable bool
	// ReadOnly (`name:type:readonly`) marks a server-managed field: it is
	// stored and returned (in <R>, readOnly) but not in <R>Input, so
	// clients cannot write it. Create sets it from initial<R>State, Update
	// keeps the stored value.
	ReadOnly bool
	// Ref (`name:uuid:ref=<resources>`) is the plural of the resource the
	// field references: the service checks on Create and Update that an
	// item with that ID exists (400 otherwise). There is no foreign key.
	// Target is resolved by Build from the tree (the resource must exist).
	Ref    string
	Target *RefTarget
	Index  int // 1-based position in --fields
}

// RefTarget is the existing resource a reference field points at.
type RefTarget struct {
	Plural      string // rooms
	Singular    string // room
	Go          string // Room (domain.Room, service.RoomRepository)
	Lower       string // room (the repository variable roomRepo in internal/app)
	Human       string // room
	HumanPlural string // rooms
	A           string // "a" or "an"
	Var         string // rooms: the service field and constructor parameter
}

// Modifiers of a field: `status:string:readonly` (server-managed) and
// `room_id:uuid:ref=rooms` (references a room).
const (
	readOnlyModifier = "readonly"
	refModifier      = "ref="
)

// Spec is the user's request.
type Spec struct {
	Name     string // plural snake_case
	Singular string // optional explicit singular
	Store    Store
	Fields   string // "title:string,body:text,published_at:time?,status:string:readonly"
}

// Resource is a validated Spec with every derived name.
type Resource struct {
	Plural      string // notes, user_profiles (URL path, table, tag)
	Singular    string // note, user_profile (Go files)
	PluralGo    string // Notes
	Go          string // Note (Go types, schema names)
	Lower       string // note, userProfile (unexported Go identifiers)
	Human       string // note, user profile
	HumanPlural string // notes, user profiles
	A           string // "a" or "an" for Human
	Store       Store
	PGModel     string // sqlc model struct (names.SQLCModel)
	Fields      []Field
	FieldSpec   string // canonical --fields value
	Migration   string // NNNNNN, set by Build for pg
}

// Reserved field names: every resource already has them.
var reservedFields = map[string]bool{"id": true, "created_at": true, "updated_at": true}

// Reserved resource names: tables the platform owns, and names whose
// generated files would collide with shared ones.
var reservedNames = map[string]string{
	"schema_migrations":      "it is the migration version table (internal/platform/pgmigrate)",
	"schema_migrations_lock": "it is the migration lock table (internal/platform/pgmigrate)",
	"dynamo":                 "internal/gen/dynamo/dynamo.gen.go is the package index",
}

// Reserved singulars: the file names of the resource (and of its
// extensions, <singular>_<topic>) would be those of gen job / gen cron
// (internal/domain/job_<name>.go, internal/app/job_<name>_test.go,
// internal/app/cron_<name>_test.go) and of the shared internal/domain/job.go
// and internal/app/cron.go.
var reservedSingulars = map[string]string{
	"job":  "names the files of gen job (internal/domain/job.go, job_<name>.go, internal/app/job_<name>_test.go)",
	"cron": "names the files of gen cron (internal/app/cron.go, cron_<name>_test.go)",
}

// maxNameLen keeps every derived Postgres identifier (table, <table>_pkey)
// within Postgres' 63-byte limit.
const maxNameLen = 50

// New validates spec and derives every name. All problems are reported
// together.
func New(spec Spec) (*Resource, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	r := &Resource{Plural: spec.Name, Store: spec.Store}
	switch spec.Store {
	case StorePG, StoreDynamo:
	default:
		fail("--store=%q: must be pg or dynamo", spec.Store)
	}

	switch {
	case spec.Name == "":
		fail("missing resource name: gen resource <name> (plural snake_case, e.g. notes or user_profiles)")
	case !names.IsSnake(spec.Name):
		fail("resource name %q: must be plural snake_case matching %s (e.g. notes, user_profiles)", spec.Name, names.SnakePattern)
	case len(spec.Name) > maxNameLen:
		fail("resource name %q: at most %d characters", spec.Name, maxNameLen)
	case reservedNames[spec.Name] != "":
		fail("resource name %q is reserved: %s", spec.Name, reservedNames[spec.Name])
	case names.IsSQLReserved(spec.Name):
		fail("resource name %q is a PostgreSQL reserved word; choose another name", spec.Name)
	default:
		r.Singular = spec.Singular
		derived, ok := names.Singular(spec.Name)
		switch {
		case r.Singular == "" && !ok:
			if many, looksSingular := names.Plural(spec.Name); looksSingular {
				fail("resource name %q looks singular; the resource name is the PLURAL: gen resource %s (the singular is derived; pass --singular only if %q really is a plural)", spec.Name, many, spec.Name)
				break
			}
			fail("cannot derive the singular of %q safely; pass --singular <name> (snake_case, e.g. --singular news_item)", spec.Name)
		case r.Singular == "":
			r.Singular = derived
		case !names.IsSnake(r.Singular):
			fail("--singular %q: must be snake_case matching %s", r.Singular, names.SnakePattern)
		case r.Singular == spec.Name:
			fail("--singular %q: must differ from the resource name (the plural)", r.Singular)
		}
	}
	if r.Singular != "" {
		r.PluralGo = names.Go(r.Plural)
		r.Go = names.Go(r.Singular)
		r.Lower = names.LowerGo(r.Singular)
		r.Human = names.Human(r.Singular)
		r.HumanPlural = names.Human(r.Plural)
		r.A = names.Article(r.Human)
		r.PGModel = names.SQLCModel(r.Plural)
		switch {
		case r.PluralGo == r.Go:
			fail("singular %q and plural %q have the same Go name %s; pass a different --singular", r.Singular, r.Plural, r.Go)
		case names.IsGoReserved(r.Lower):
			fail("singular %q is a Go keyword or predeclared identifier (it names an unexported method); choose another name or pass --singular", r.Lower)
		case reservedSingulars[r.Singular] != "":
			fail("resource name %q is reserved: its singular %q %s; choose another name", r.Plural, r.Singular, reservedSingulars[r.Singular])
		}
	}

	fields, err := ParseFields(spec.Fields)
	if err != nil {
		errs = append(errs, err)
	}
	r.Fields = fields
	r.FieldSpec = FormatFields(fields)
	for _, f := range r.RefFields() {
		switch {
		case f.Ref == spec.Name:
			fail("--fields %q: a resource cannot reference itself (the referenced resource must exist before gen resource runs); add the field in a later migration and check it in your own service code", f.Name+":"+f.Spec()+":"+refModifier+f.Ref)
		case spec.Store == StorePG && len(r.RefIndexName(f)) > 63:
			fail("--fields %q: the index %s would exceed Postgres' 63-byte identifier limit; shorten the field name", f.Name, r.RefIndexName(f))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return r, nil
}

// ParseFields parses --fields. All problems are reported together.
func ParseFields(s string) ([]Field, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New(`--fields is required: a comma-separated list of name:type, e.g. --fields "title:string,body:text,published_at:time?" (types: ` + typeList() + `; a trailing ? makes a field nullable; name:type:readonly makes it server-managed; name:uuid:ref=<resources> references an existing resource)`)
	}
	var (
		errs   []error
		fields []Field
		seen   = map[string]bool{}
		seenGo = map[string]string{"ID": "id", "CreatedAt": "created_at", "UpdatedAt": "updated_at"}
	)
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	for i, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		segs := strings.Split(part, ":")
		for j := range segs {
			segs[j] = strings.TrimSpace(segs[j])
		}
		name, typ, mods := segs[0], "", []string(nil)
		if len(segs) > 1 {
			typ, mods = segs[1], segs[2:]
		}
		if len(segs) < 2 || name == "" || typ == "" {
			fail("--fields entry %d %q: want name:type, e.g. title:string or published_at:time? (or status:string:readonly, room_id:uuid:ref=rooms)", i+1, part)
			continue
		}
		f := Field{Name: name, Go: names.Go(name), Index: i + 1}
		bad := false
		if target, ok := refSpelling(typ); ok {
			fail("--fields %q: a reference is a uuid field with the modifier ref=<resources>: write %s:uuid:ref=%s (%s:uuid?:ref=%s if it may be null)", part, name, target, name, target)
			continue
		}
		for _, mod := range mods {
			switch {
			case mod == readOnlyModifier && !f.ReadOnly:
				f.ReadOnly = true
			case strings.HasPrefix(mod, refModifier) && f.Ref == "":
				f.Ref = strings.TrimPrefix(mod, refModifier)
				if !names.IsSnake(f.Ref) {
					fail("--fields %q: ref=%s: name the referenced resource by its plural snake_case name, as in gen resource (e.g. ref=rooms)", part, f.Ref)
					bad = true
				}
			default:
				switch target, ok := refSpelling(mod); {
				case ok && strings.HasPrefix(mod, refModifier):
					fail("--fields %q: more than one ref=; a field references one resource", part)
				case ok:
					fail("--fields %q: write the reference as ref=%s (no parentheses: they need quoting in the shell)", part, target)
				case mod == readOnlyModifier:
					fail("--fields %q: :%s appears twice", part, readOnlyModifier)
				default:
					fail("--fields %q: unknown modifier %q; the modifiers are %s (name:type:readonly, e.g. status:string:readonly) and %s<resources> (name:uuid:ref=<resources>, e.g. room_id:uuid:ref=rooms)", part, mod, readOnlyModifier, refModifier)
				}
				bad = true
			}
		}
		if f.ReadOnly && f.Ref != "" {
			fail("--fields %q: a reference cannot be :readonly: the service checks references that clients write (Create, Update); a server-managed reference is set by your own service code, which checks it itself", part)
			bad = true
		}
		if base, found := strings.CutSuffix(typ, "!"); found && len(mods) == 0 {
			fail("--fields %q: a server-managed (read-only) field is written %s:%s:readonly, not with a trailing !", part, name, strings.TrimSuffix(base, "!"))
			continue
		}
		if base, found := strings.CutSuffix(typ, "?"); found {
			f.Nullable, typ = true, base
		}
		f.Type = Type(typ)
		switch {
		case !slices.Contains(types, f.Type):
			fail("--fields %q: unknown type %q; use one of %s, optionally with a trailing ? for nullable", part, typ, typeList())
			bad = true
		case f.Ref != "" && f.Type != TypeUUID:
			fail("--fields %q: a reference holds the referenced item's ID, so its type is uuid: write %s:uuid:ref=%s", part, name, f.Ref)
			bad = true
		}
		switch {
		case !names.IsSnake(name):
			fail("--fields %q: field name must be snake_case matching %s", part, names.SnakePattern)
			bad = true
		case reservedFields[name]:
			fail("--fields %q: id, created_at and updated_at are reserved (every resource already has them); remove it", part)
			bad = true
		case strings.HasPrefix(name, "gsi_"):
			fail("--fields %q: names starting with gsi_ are reserved for DynamoDB index keys", part)
			bad = true
		case names.IsSQLReserved(name):
			fail("--fields %q: %q is a PostgreSQL reserved word; choose another name (e.g. %s_name)", part, name, name)
			bad = true
		case len(name) > 63:
			fail("--fields %q: field names are at most 63 characters (Postgres identifier limit)", part)
			bad = true
		case seen[name]:
			fail("--fields: %q appears twice", name)
			bad = true
		case seenGo[f.Go] != "":
			fail("--fields %q: its Go name %s collides with %q", part, f.Go, seenGo[f.Go])
			bad = true
		}
		if bad {
			continue
		}
		seen[name], seenGo[f.Go] = true, name
		fields = append(fields, f)
	}
	if len(errs) == 0 && !slices.ContainsFunc(fields, Field.Writable) {
		fail("--fields: every field is :readonly; at least one must be client-writable (<R>Input would be empty, and PUT would have nothing to replace)")
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return fields, nil
}

// FormatFields is the canonical --fields spelling of fields.
func FormatFields(fields []Field) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f.Name + ":" + f.Spec()
		if f.ReadOnly {
			parts[i] += ":" + readOnlyModifier
		}
		if f.Ref != "" {
			parts[i] += ":" + refModifier + f.Ref
		}
	}
	return strings.Join(parts, ",")
}

// refSpelling recognizes the spellings of a reference that are not the
// modifier ref=<resources>: ref(rooms), ref=rooms in the type position,
// and returns the referenced name.
func refSpelling(s string) (string, bool) {
	if t, ok := strings.CutPrefix(s, "ref("); ok {
		return strings.TrimSuffix(strings.TrimSuffix(t, "?"), ")"), true
	}
	if t, ok := strings.CutPrefix(s, refModifier); ok {
		return strings.TrimSuffix(t, "?"), true
	}
	return "", false
}

func typeList() string {
	s := make([]string, len(types))
	for i, t := range types {
		s[i] = string(t)
	}
	return strings.Join(s, ", ")
}

// Spec is the field's type as written in --fields and db/dynamo/*.yaml
// (without the :readonly modifier, which the stores do not know).
func (f Field) Spec() string {
	if f.Nullable {
		return string(f.Type) + "?"
	}
	return string(f.Type)
}

// Required reports whether the field is required (not nullable).
func (f Field) Required() bool { return !f.Nullable }

// Writable reports whether clients write the field (it is in <R>Input).
func (f Field) Writable() bool { return !f.ReadOnly }

// InputFields are the client-writable fields: <R>Input in the OpenAPI spec,
// service.<R>Input, the test inputs and the HTTP validation cases.
func (r *Resource) InputFields() []Field {
	var out []Field
	for _, f := range r.Fields {
		if f.Writable() {
			out = append(out, f)
		}
	}
	return out
}

// ReadOnlyFields are the server-managed fields (name:type:readonly).
func (r *Resource) ReadOnlyFields() []Field {
	var out []Field
	for _, f := range r.Fields {
		if f.ReadOnly {
			out = append(out, f)
		}
	}
	return out
}

// HasReadOnly reports whether any field is server-managed.
func (r *Resource) HasReadOnly() bool {
	return slices.ContainsFunc(r.Fields, func(f Field) bool { return f.ReadOnly })
}

// InputHasRequired reports whether any client-writable field is required.
func (r *Resource) InputHasRequired() bool {
	return slices.ContainsFunc(r.InputFields(), Field.Required)
}

// InputHasNullable reports whether any client-writable field is nullable.
func (r *Resource) InputHasNullable() bool {
	return slices.ContainsFunc(r.InputFields(), func(f Field) bool { return f.Nullable })
}

// IsTime reports whether the field is a time (nullable or not).
func (f Field) IsTime() bool { return f.Type == TypeTime }

// InputHasTime reports whether any client-writable field is a time (they
// are range-checked by <R>Input.validate).
func (r *Resource) InputHasTime() bool {
	return slices.ContainsFunc(r.InputFields(), Field.IsTime)
}

// RefFields are the fields that reference another resource.
func (r *Resource) RefFields() []Field {
	var out []Field
	for _, f := range r.Fields {
		if f.Ref != "" {
			out = append(out, f)
		}
	}
	return out
}

// RefFunc names the servicetest function that returns the ID <R>Input(n)
// references in f: reservationRoomID.
func (r *Resource) RefFunc(f Field) string { return r.Lower + f.Go }

// HasRefs reports whether any field references another resource.
func (r *Resource) HasRefs() bool { return len(r.RefFields()) > 0 }

// Parents are the referenced resources, once each, in field order: each is
// one more dependency of the service (its repository).
func (r *Resource) Parents() []*RefTarget {
	var out []*RefTarget
	for _, f := range r.RefFields() {
		if f.Target != nil && !slices.ContainsFunc(out, func(t *RefTarget) bool { return t.Plural == f.Target.Plural }) {
			out = append(out, f.Target)
		}
	}
	return out
}

// RefIndexMigrationName is the migration (pg) that indexes the reference
// field f: create_<plural>_<field>_idx, like create_notes_created_at_idx.
func (r *Resource) RefIndexMigrationName(f Field) string {
	return "create_" + r.RefIndexName(f)
}

// RefIndexName is the pg index on a reference field (and id), and the
// DynamoDB index name is by_<field>.
func (r *Resource) RefIndexName(f Field) string { return r.Plural + "_" + f.Name + "_idx" }

// HasNullable reports whether any field is nullable.
func (r *Resource) HasNullable() bool {
	return slices.ContainsFunc(r.Fields, func(f Field) bool { return f.Nullable })
}
