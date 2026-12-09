// Package dynamogen implements `go run ./tools/gen dynamo`: it parses the
// table declarations in db/dynamo/*.yaml and regenerates, wholesale,
// internal/gen/dynamo/*.gen.go and infra/tables_gen.go from them.
//
// The declaration format is documented in docs/agents/dynamo.md
// and enforced here: unknown keys, unknown types, undeclared key
// attributes and duplicate names are errors that name the file, the line
// and the key.
package dynamogen

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bankai-tensei/go-keyway/tools/gen/internal/names"
)

// Type is an attribute's field type, spelled as in `gen resource --fields`.
type Type string

// The field types. Each maps to one DynamoDB attribute type and Go type.
const (
	TypeString Type = "string" // S, string
	TypeText   Type = "text"   // S, string (same storage as string)
	TypeInt    Type = "int"    // N, int64
	TypeBool   Type = "bool"   // BOOL, bool
	TypeTime   Type = "time"   // S, time.Time as fixed-width RFC 3339 UTC with microseconds
	TypeUUID   Type = "uuid"   // S, uuid.UUID in canonical lower-case form
)

var types = []Type{TypeString, TypeText, TypeInt, TypeBool, TypeTime, TypeUUID}

func (t Type) valid() bool { return slices.Contains(types, t) }

// keyable reports whether the type can be a table or index key
// (DynamoDB keys are S, N or B; BOOL cannot be a key).
func (t Type) keyable() bool { return t != TypeBool }

// Attr is one declared attribute.
type Attr struct {
	Name     string // snake_case; also the DynamoDB attribute name
	GoName   string // exported Go field name
	Type     Type
	Nullable bool // declared with a trailing "?": absent from the item when nil
}

// KeyPart is an index partition key: either an attribute or a constant.
type KeyPart struct {
	Attr  *Attr  // set for an attribute key
	Const string // set for a constant key
}

// Index is one global secondary index.
type Index struct {
	Name   string // snake_case; also the DynamoDB index name
	GoName string
	PK     KeyPart
	SK     *Attr // nil when the index has no sort key
}

// ConstAttr is the DynamoDB attribute that holds a constant partition key.
func (ix *Index) ConstAttr() string { return "gsi_" + ix.Name + "_pk" }

// Table is one parsed declaration file.
type Table struct {
	File    string // as given to Parse, for messages
	Name    string // logical table name == file stem
	GoName  string
	Attrs   []*Attr
	PK      *Attr
	SK      *Attr // nil when the table has no sort key
	Indexes []*Index
}

// reservedPrefix is used for generated attributes (constant index keys).
const reservedPrefix = "gsi_"

var constPattern = regexp.MustCompile(`^[A-Za-z0-9_.:#-]{1,64}$`)

// parser collects every problem in one file.
type parser struct {
	file string
	errs []error
}

func (p *parser) failf(n *yaml.Node, key, format string, args ...any) {
	line := 0
	if n != nil {
		line = n.Line
	}
	p.errs = append(p.errs, fmt.Errorf("%s:%d: %s: %s", p.file, line, key, fmt.Sprintf(format, args...)))
}

// Parse parses and validates one declaration. file is used in messages
// and its stem must equal the declared table name.
func Parse(file string, src []byte) (*Table, error) {
	p := &parser{file: file}
	t := p.parse(src)
	if err := errors.Join(p.errs...); err != nil {
		return nil, err
	}
	return t, nil
}

func (p *parser) parse(src []byte) *Table {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		p.errs = append(p.errs, fmt.Errorf("%s: %w", p.file, err))
		return nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		p.failf(&doc, "(top level)", "must be a mapping with keys table, attributes, key, indexes")
		return nil
	}
	top := p.mapping(doc.Content[0], "(top level)", []string{"table", "attributes", "key", "indexes"}, []string{"table", "attributes", "key"})
	t := &Table{File: p.file}

	if n := top["table"]; n != nil {
		t.Name = p.scalar(n, "table")
		stem := strings.TrimSuffix(filepath.Base(p.file), filepath.Ext(p.file))
		switch {
		case t.Name == "":
		case !names.IsSnake(t.Name):
			p.failf(n, "table", "%q must match %s", t.Name, names.SnakePattern)
		case reservedTables[t.Name]:
			p.failf(n, "table", "%q is reserved (its generated file would collide with %s)", t.Name, IndexFile)
		case t.Name != stem:
			p.failf(n, "table", "%q must equal the file name %q (one resource = one file = one table)", t.Name, stem)
		}
		t.GoName = names.Go(t.Name)
	}

	byName := map[string]*Attr{}
	if n := top["attributes"]; n != nil {
		t.Attrs = p.attributes(n, byName)
	}

	if n := top["key"]; n != nil {
		k := p.mapping(n, "key", []string{"pk", "sk"}, []string{"pk"})
		if kn := k["pk"]; kn != nil {
			t.PK = p.keyAttr(kn, "key.pk", byName, false)
		}
		if kn := k["sk"]; kn != nil {
			t.SK = p.keyAttr(kn, "key.sk", byName, false)
			if t.SK != nil && t.SK == t.PK {
				p.failf(kn, "key.sk", "must differ from key.pk")
			}
		}
	}

	if n := top["indexes"]; n != nil {
		t.Indexes = p.indexes(n, byName)
	}
	return t
}

// mapping checks that n is a mapping with string keys from allowed,
// no duplicates and every required key, and returns the values by key.
func (p *parser) mapping(n *yaml.Node, key string, allowed, required []string) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	if n.Kind != yaml.MappingNode {
		p.failf(n, key, "must be a mapping with keys %s", strings.Join(allowed, ", "))
		return out
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		k := kn.Value
		switch {
		case !slices.Contains(allowed, k):
			p.failf(kn, joinKey(key, k), "unknown key (allowed: %s)", strings.Join(allowed, ", "))
		case out[k] != nil:
			p.failf(kn, joinKey(key, k), "duplicate key")
		default:
			out[k] = vn
		}
	}
	for _, r := range required {
		if out[r] == nil {
			p.failf(n, joinKey(key, r), "required key is missing")
		}
	}
	return out
}

// scalar returns n's value if it is a non-empty string scalar.
func (p *parser) scalar(n *yaml.Node, key string) string {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || n.Value == "" {
		p.failf(n, key, "must be a non-empty string")
		return ""
	}
	return n.Value
}

func (p *parser) attributes(n *yaml.Node, byName map[string]*Attr) []*Attr {
	if n.Kind != yaml.MappingNode || len(n.Content) == 0 {
		p.failf(n, "attributes", "must be a non-empty mapping of name: type (types: %s; append ? for nullable)", typeList())
		return nil
	}
	var attrs []*Attr
	goNames := map[string]string{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		name := kn.Value
		key := "attributes." + name
		if !names.IsSnake(name) {
			p.failf(kn, key, "attribute name must match %s", names.SnakePattern)
			continue
		}
		if strings.HasPrefix(name, reservedPrefix) {
			p.failf(kn, key, "attribute names starting with %q are reserved for generated index keys", reservedPrefix)
			continue
		}
		if byName[name] != nil {
			p.failf(kn, key, "duplicate attribute")
			continue
		}
		raw := p.scalar(vn, key)
		if raw == "" {
			continue
		}
		a := &Attr{Name: name, GoName: names.Go(name)}
		a.Type = Type(strings.TrimSuffix(raw, "?"))
		a.Nullable = strings.HasSuffix(raw, "?")
		if !a.Type.valid() {
			p.failf(vn, key, "unknown type %q (types: %s; append ? for nullable)", raw, typeList())
			continue
		}
		if other, ok := goNames[a.GoName]; ok {
			p.failf(kn, key, "Go field name %s collides with attribute %q", a.GoName, other)
			continue
		}
		if a.GoName == "Marshal" {
			p.failf(kn, key, "Go field name %s collides with the generated item method", a.GoName)
			continue
		}
		goNames[a.GoName] = name
		byName[name] = a
		attrs = append(attrs, a)
	}
	return attrs
}

// keyAttr resolves an attribute used as a key. Table keys may not be
// nullable; index keys may (the index is then sparse).
func (p *parser) keyAttr(n *yaml.Node, key string, byName map[string]*Attr, nullableOK bool) *Attr {
	name := p.scalar(n, key)
	if name == "" {
		return nil
	}
	a := byName[name]
	switch {
	case a == nil:
		p.failf(n, key, "attribute %q is not declared in attributes", name)
		return nil
	case !a.Type.keyable():
		p.failf(n, key, "attribute %q has type %s, which cannot be a key", name, a.Type)
		return nil
	case a.Nullable && !nullableOK:
		p.failf(n, key, "attribute %q is nullable; table keys must be non-nullable", name)
		return nil
	}
	return a
}

func (p *parser) indexes(n *yaml.Node, byName map[string]*Attr) []*Index {
	if n.Kind != yaml.MappingNode {
		p.failf(n, "indexes", "must be a mapping of index name: {pk: ..., sk: ...}")
		return nil
	}
	var out []*Index
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		name := kn.Value
		key := "indexes." + name
		if !names.IsSnake(name) {
			p.failf(kn, key, "index name must match %s", names.SnakePattern)
			continue
		}
		if seen[name] {
			p.failf(kn, key, "duplicate index")
			continue
		}
		seen[name] = true
		ix := &Index{Name: name, GoName: names.Go(name)}
		m := p.mapping(vn, key, []string{"pk", "sk"}, []string{"pk"})
		if pn := m["pk"]; pn != nil {
			ix.PK = p.indexPK(pn, key+".pk", byName)
		}
		if sn := m["sk"]; sn != nil {
			ix.SK = p.keyAttr(sn, key+".sk", byName, true)
			if ix.SK != nil && ix.SK == ix.PK.Attr {
				p.failf(sn, key+".sk", "must differ from the index pk")
			}
		}
		out = append(out, ix)
	}
	return out
}

// indexPK parses `pk: <attribute>` or `pk: {const: <value>}`.
func (p *parser) indexPK(n *yaml.Node, key string, byName map[string]*Attr) KeyPart {
	if n.Kind == yaml.MappingNode {
		m := p.mapping(n, key, []string{"const"}, []string{"const"})
		cn := m["const"]
		if cn == nil {
			return KeyPart{}
		}
		v := p.scalar(cn, key+".const")
		if v != "" && !constPattern.MatchString(v) {
			p.failf(cn, key+".const", "%q must match %s", v, constPattern)
			return KeyPart{}
		}
		return KeyPart{Const: v}
	}
	return KeyPart{Attr: p.keyAttr(n, key, byName, true)}
}

func joinKey(parent, k string) string {
	if parent == "(top level)" {
		return k
	}
	return parent + "." + k
}

func typeList() string {
	s := make([]string, len(types))
	for i, t := range types {
		s[i] = string(t)
	}
	return strings.Join(s, ", ")
}
