package dynamogen

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"path"
	"text/template"
)

// Output paths, relative to the repository root.
const (
	SpecDir   = "db/dynamo"
	GenDir    = "internal/gen/dynamo"
	InfraFile = "infra/tables_gen.go"
	// IndexFile is the package-level file listing every table. Its stem
	// is reserved as a table name.
	IndexFile = GenDir + "/dynamo.gen.go"
)

// reservedTables cannot be table names because their generated file would
// collide with IndexFile.
var reservedTables = map[string]bool{"dynamo": true}

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").ParseFS(templateFS, "templates/*.tmpl"))

// goType, encoder and decoder describe how a Type is represented in Go and
// in the ddb runtime (internal/platform/ddb).
var typeInfo = map[Type]struct {
	goType, enc, dec, scalar, cdk string
}{
	TypeString: {"string", "ddb.S", "String", "S", "STRING"},
	TypeText:   {"string", "ddb.S", "String", "S", "STRING"},
	TypeInt:    {"int64", "ddb.N", "Int", "N", "NUMBER"},
	TypeBool:   {"bool", "ddb.Bool", "Bool", "", ""},
	TypeTime:   {"time.Time", "ddb.Time", "Time", "S", "STRING"},
	TypeUUID:   {"uuid.UUID", "ddb.UUID", "UUID", "S", "STRING"},
}

// Template views. Everything the templates print is computed here, so
// the templates contain no logic beyond ranges and ifs.

type fieldView struct {
	Name     string // attribute name
	GoName   string
	GoType   string // with * when nullable
	Enc      string // encoder function
	Dec      string // Decoder method
	Nullable bool
	checked  bool // encoded by ddb.Encoder (Marshal returns its error)
}

// Marshal is the expression that encodes expr (the field's base type) in
// the item's Marshal method. Only some times can be written in a form the
// Decoder reads back (four-digit years), so times go through the checking
// ddb.Encoder e; everything else uses the plain encoder.
func (f fieldView) Marshal(expr string) string {
	if f.checked {
		return fmt.Sprintf("e.Time(%q, %s)", f.Name, expr)
	}
	return f.Enc + "(" + expr + ")"
}

type keyView struct {
	Name   string // attribute name
	GoType string
	Enc    string
	Scalar string // S or N (CreateTableInput)
	CDK    string // STRING or NUMBER (CDK AttributeType_*)
}

type indexView struct {
	Name, GoName string
	PKAttr       string // DynamoDB attribute of the partition key
	Const        string // constant partition key value, or ""
	PKField      *fieldView
	PKKey        keyView
	SK           *keyView
}

type tableView struct {
	Source  string // db/dynamo/<name>.yaml
	Name    string
	GoName  string
	Fields  []fieldView
	PK      keyView
	SK      *keyView
	Indexes []indexView
	Defs    []keyView // attribute definitions: every key attribute once
	Time    bool      // imports time
	UUID    bool      // imports uuid
}

func newKey(name string, t Type) keyView {
	ti := typeInfo[t]
	return keyView{Name: name, GoType: ti.goType, Enc: ti.enc, Scalar: ti.scalar, CDK: ti.cdk}
}

func newField(a *Attr) fieldView {
	ti := typeInfo[a.Type]
	f := fieldView{Name: a.Name, GoName: a.GoName, GoType: ti.goType, Enc: ti.enc, Dec: ti.dec, Nullable: a.Nullable}
	f.checked = a.Type == TypeTime
	if a.Nullable {
		f.GoType = "*" + f.GoType
		f.Dec += "Ptr"
	}
	return f
}

func newTableView(t *Table) tableView {
	v := tableView{Source: path.Join(SpecDir, t.Name+".yaml"), Name: t.Name, GoName: t.GoName}
	for _, a := range t.Attrs {
		v.Fields = append(v.Fields, newField(a))
		v.Time = v.Time || a.Type == TypeTime
		v.UUID = v.UUID || a.Type == TypeUUID
	}
	seen := map[string]bool{}
	def := func(k keyView) {
		if !seen[k.Name] {
			seen[k.Name] = true
			v.Defs = append(v.Defs, k)
		}
	}
	v.PK = newKey(t.PK.Name, t.PK.Type)
	def(v.PK)
	if t.SK != nil {
		sk := newKey(t.SK.Name, t.SK.Type)
		v.SK = &sk
		def(sk)
	}
	for _, ix := range t.Indexes {
		iv := indexView{Name: ix.Name, GoName: ix.GoName}
		if ix.PK.Attr != nil {
			f := newField(ix.PK.Attr)
			f.GoType = typeInfo[ix.PK.Attr.Type].goType // queries take a value, not a pointer
			iv.PKField = &f
			iv.PKAttr = ix.PK.Attr.Name
			iv.PKKey = newKey(ix.PK.Attr.Name, ix.PK.Attr.Type)
		} else {
			iv.Const = ix.PK.Const
			iv.PKAttr = ix.ConstAttr()
			iv.PKKey = newKey(ix.ConstAttr(), TypeString)
		}
		def(iv.PKKey)
		if ix.SK != nil {
			sk := newKey(ix.SK.Name, ix.SK.Type)
			iv.SK = &sk
			def(sk)
		}
		v.Indexes = append(v.Indexes, iv)
	}
	return v
}

// Render returns every generated file for the given tables (sorted by
// name), keyed by path relative to the repository root. The output
// depends only on the tables: no timestamps, no map iteration order.
func Render(tables []*Table) (map[string][]byte, error) {
	views := make([]tableView, len(tables))
	for i, t := range tables {
		views[i] = newTableView(t)
	}
	out := map[string][]byte{}
	for _, v := range views {
		b, err := execute("table.go.tmpl", v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", v.Source, err)
		}
		out[path.Join(GenDir, v.Name+".gen.go")] = b
	}
	var err error
	if out[IndexFile], err = execute("index.go.tmpl", views); err != nil {
		return nil, err
	}
	if out[InfraFile], err = execute("infra.go.tmpl", views); err != nil {
		return nil, err
	}
	return out, nil
}

func execute(name string, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		return nil, fmt.Errorf("template %s: %w", name, err)
	}
	src, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("template %s produced invalid Go: %w\n%s", name, err, buf.Bytes())
	}
	return src, nil
}
