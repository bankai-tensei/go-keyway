package sqlstmt

import "strings"

// Kind is the shape of a statement. Everything migrations may contain has
// its own Kind; anything else is KindOther.
type Kind int

const (
	// KindOther is any statement that is not one of the kinds below.
	KindOther Kind = iota
	// KindCreateTable is CREATE [modifier] TABLE.
	KindCreateTable
	// KindCreateIndex is CREATE [UNIQUE] INDEX.
	KindCreateIndex
	// KindAddColumn is ALTER TABLE … ADD COLUMN.
	KindAddColumn
	// KindDropColumn is ALTER TABLE … DROP COLUMN.
	KindDropColumn
	// KindDropTable is DROP TABLE.
	KindDropTable
	// KindDropIndex is DROP INDEX.
	KindDropIndex
)

func (k Kind) String() string {
	switch k {
	case KindCreateTable:
		return "CREATE TABLE"
	case KindCreateIndex:
		return "CREATE INDEX"
	case KindAddColumn:
		return "ALTER TABLE … ADD COLUMN"
	case KindDropColumn:
		return "ALTER TABLE … DROP COLUMN"
	case KindDropTable:
		return "DROP TABLE"
	case KindDropIndex:
		return "DROP INDEX"
	default:
		return "other"
	}
}

// Info is what Classify found out about a statement. Fields that do not
// apply to the statement's Kind are zero.
type Info struct {
	Kind Kind
	// Verb is the statement's leading keywords in upper case, for messages
	// ("INSERT", "CREATE TRIGGER", "ALTER TABLE … ALTER", ...).
	Verb string
	// IfExists is true when the statement carries IF NOT EXISTS (CREATE …,
	// ADD COLUMN) or IF EXISTS (DROP …, DROP COLUMN) on the object it
	// creates or drops. For ADD/DROP COLUMN that object is the column.
	IfExists bool
	// Name is the created or dropped table, index or column as written
	// (schema-qualified names keep their dots and quotes). Empty when the
	// statement names none (CREATE INDEX ON t (...)).
	Name string
	// Table is the table an index or column belongs to, as written.
	Table string
	// Unique is CREATE UNIQUE INDEX.
	Unique bool
	// Concurrently is CREATE/DROP INDEX CONCURRENTLY.
	Concurrently bool
	// Async is CREATE INDEX ASYNC written by hand.
	Async bool
	// Modifier is TEMP, TEMPORARY, UNLOGGED, GLOBAL or LOCAL in
	// CREATE <modifier> TABLE, upper-cased; "" when absent.
	Modifier string
	// NoColumnList is CREATE TABLE without a parenthesized column list
	// (CREATE TABLE … AS, … PARTITION OF, … OF type).
	NoColumnList bool
	// Multiple is true when one statement does several things: several
	// ALTER TABLE actions, or DROP TABLE/INDEX of several objects.
	Multiple bool
	// MissingColumnKeyword is ALTER TABLE … ADD/DROP <name> without the
	// COLUMN keyword. Kind is still KindAddColumn/KindDropColumn.
	MissingColumnKeyword bool
	// NotNull and Default report NOT NULL / DEFAULT on an added column.
	NotNull, Default bool
	// ColumnConstraints lists, upper-cased and in order, the constraints
	// PRIMARY KEY, UNIQUE, REFERENCES, CHECK and GENERATED on an added
	// column (ALTER TABLE … ADD COLUMN).
	ColumnConstraints []string
	// IndexMethod is the access method of CREATE INDEX … USING <method>,
	// lower-cased; "" when absent (btree).
	IndexMethod string
	// PartitionBy is CREATE TABLE (…) PARTITION BY ….
	PartitionBy bool
	// ArrayColumns and SerialColumns list columns (CREATE TABLE, ADD
	// COLUMN) whose type is an array (int[], ARRAY) or serial-family.
	ArrayColumns, SerialColumns []string

	// indexAt is the offset in the source just past the INDEX keyword of a
	// CREATE INDEX (where ASYNC goes).
	indexAt int
}

// Classify recognizes the statement shapes migrations may use.
func Classify(s Statement) Info {
	p := &parser{toks: s.Tokens}
	info := Info{Verb: verb(s.Tokens)}
	switch {
	case p.peek(0).is("create"):
		p.classifyCreate(&info)
	case p.peek(0).is("alter") && p.peek(1).is("table"):
		p.classifyAlterTable(&info)
	case p.peek(0).is("drop") && (p.peek(1).is("table") || p.peek(1).is("index")):
		p.classifyDrop(&info)
	}
	return info
}

// RewriteAsync returns the CREATE [UNIQUE] INDEX statement s rewritten to
// Aurora DSQL's CREATE [UNIQUE] INDEX ASYNC. ok is false when s is not a
// CREATE INDEX, or already ASYNC.
func RewriteAsync(s Statement) (sql string, ok bool) {
	info := Classify(s)
	if info.Kind != KindCreateIndex || info.Async || info.indexAt == 0 {
		return "", false
	}
	at := info.indexAt - s.Pos
	return s.Text[:at] + " ASYNC" + s.Text[at:], true
}

// verb renders the leading keywords of a statement for messages.
func verb(toks []Token) string {
	if len(toks) == 0 || toks[0].Kind != Word {
		return ""
	}
	words := []string{toks[0].Value}
	switch toks[0].Value {
	case "create", "drop":
		for _, t := range toks[1:] {
			if t.Kind != Word {
				break
			}
			words = append(words, t.Value)
			if !modifierWords[t.Value] {
				break
			}
		}
	case "alter":
		if len(toks) > 1 && toks[1].Kind == Word {
			words = append(words, toks[1].Value)
		}
		if len(toks) > 1 && toks[1].is("table") {
			p := &parser{toks: toks, i: 2}
			p.ifExists()
			p.keyword("only")
			if p.name() != "" && p.peek(0).Kind == Word {
				words = append(words, "…", p.peek(0).Value)
			}
		}
	}
	return strings.ToUpper(strings.Join(words, " "))
}

// modifierWords may appear between CREATE/DROP and the object type.
var modifierWords = map[string]bool{
	"or": true, "replace": true, "unique": true, "temp": true, "temporary": true,
	"unlogged": true, "global": true, "local": true, "materialized": true,
	"recursive": true, "trusted": true, "procedural": true, "constraint": true,
}

type parser struct {
	toks []Token
	i    int
}

func (p *parser) peek(n int) Token {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return Token{Kind: Punct} // end of statement
}

func (p *parser) done() bool { return p.i >= len(p.toks) }

// keyword consumes kw if it is next.
func (p *parser) keyword(kw string) bool {
	if p.peek(0).is(kw) {
		p.i++
		return true
	}
	return false
}

// ifExists consumes IF EXISTS or IF NOT EXISTS.
func (p *parser) ifExists() bool {
	switch {
	case p.peek(0).is("if") && p.peek(1).is("exists"):
		p.i += 2
		return true
	case p.peek(0).is("if") && p.peek(1).is("not") && p.peek(2).is("exists"):
		p.i += 3
		return true
	}
	return false
}

// name consumes a possibly qualified name (a.b."c") and returns it as
// written, or "" if the next token is not a name.
func (p *parser) name() string {
	var b strings.Builder
	for {
		t := p.peek(0)
		if t.Kind != Word && t.Kind != QuotedIdent {
			break
		}
		b.WriteString(t.Text)
		p.i++
		if !p.peek(0).punct(".") {
			break
		}
		b.WriteString(".")
		p.i++
	}
	return b.String()
}

func (p *parser) classifyCreate(info *Info) {
	p.i++ // CREATE
	switch t := p.peek(0); {
	case t.is("unique") && p.peek(1).is("index"):
		info.Unique = true
		p.i++
		fallthrough
	case p.peek(0).is("index"):
		info.Kind = KindCreateIndex
		info.indexAt = p.peek(0).End
		p.i++
		for {
			if p.keyword("async") {
				info.Async = true
				continue
			}
			if p.keyword("concurrently") {
				info.Concurrently = true
				continue
			}
			break
		}
		info.IfExists = p.ifExists()
		if !p.peek(0).is("on") {
			info.Name = p.name()
		}
		if p.keyword("on") {
			p.keyword("only")
			info.Table = p.name()
			if p.keyword("using") && p.peek(0).Kind == Word {
				info.IndexMethod = p.peek(0).Value
				p.i++
			}
		}
	case t.is("temp") || t.is("temporary") || t.is("unlogged") || t.is("global") || t.is("local"):
		mod := strings.ToUpper(t.Value)
		p.i++
		if (mod == "GLOBAL" || mod == "LOCAL") && (p.peek(0).is("temp") || p.peek(0).is("temporary")) {
			mod += " " + strings.ToUpper(p.peek(0).Value)
			p.i++
		}
		if !p.peek(0).is("table") {
			return
		}
		info.Modifier = mod
		fallthrough
	case p.peek(0).is("table"):
		info.Kind = KindCreateTable
		p.i++
		info.IfExists = p.ifExists()
		info.Name = p.name()
		if !p.peek(0).punct("(") {
			info.NoColumnList = true
			return
		}
		for _, el := range p.parenList() {
			col := columnDef(el)
			if col.name == "" {
				continue // table constraint
			}
			if col.array {
				info.ArrayColumns = append(info.ArrayColumns, col.name)
			}
			if col.serial {
				info.SerialColumns = append(info.SerialColumns, col.name)
			}
		}
		info.PartitionBy = p.peek(0).is("partition") && p.peek(1).is("by")
	}
}

func (p *parser) classifyAlterTable(info *Info) {
	p.i += 2 // ALTER TABLE
	p.ifExists()
	p.keyword("only")
	info.Table = p.name()
	p.keyword("*")
	switch {
	case p.peek(0).is("add"):
		p.i++
		info.Kind = KindAddColumn
		if !p.keyword("column") {
			if t := p.peek(0); t.Kind == Word && tableConstraintWords[t.Value] {
				info.Kind = KindOther // ADD CONSTRAINT / PRIMARY KEY / ...
				return
			}
			info.MissingColumnKeyword = true
		}
		info.IfExists = p.ifExists()
		el, more := p.untilComma()
		info.Multiple = more
		col := columnDef(el)
		info.Name = col.name
		info.NotNull, info.Default = col.notNull, col.hasDefault
		info.ColumnConstraints = col.constraints
		if col.array {
			info.ArrayColumns = append(info.ArrayColumns, col.name)
		}
		if col.serial {
			info.SerialColumns = append(info.SerialColumns, col.name)
		}
	case p.peek(0).is("drop"):
		p.i++
		info.Kind = KindDropColumn
		if !p.keyword("column") {
			if p.peek(0).is("constraint") {
				info.Kind = KindOther // DROP CONSTRAINT
				return
			}
			info.MissingColumnKeyword = true
		}
		info.IfExists = p.ifExists()
		info.Name = p.name()
		_, info.Multiple = p.untilComma()
	}
}

func (p *parser) classifyDrop(info *Info) {
	p.i++ // DROP
	if p.keyword("table") {
		info.Kind = KindDropTable
	} else {
		p.i++ // INDEX
		info.Kind = KindDropIndex
		info.Concurrently = p.keyword("concurrently")
	}
	info.IfExists = p.ifExists()
	info.Name = p.name()
	_, info.Multiple = p.untilComma()
}

// tableConstraintWords start a table constraint rather than a column.
var tableConstraintWords = map[string]bool{
	"constraint": true, "primary": true, "unique": true, "check": true,
	"foreign": true, "exclude": true, "like": true,
}

// parenList consumes a parenthesized list and returns its top-level
// comma-separated elements.
func (p *parser) parenList() [][]Token {
	p.i++ // (
	var (
		out   [][]Token
		cur   []Token
		depth = 1
	)
	for ; !p.done(); p.i++ {
		t := p.peek(0)
		switch {
		case t.punct("("):
			depth++
		case t.punct(")"):
			depth--
			if depth == 0 {
				p.i++
				return append(out, cur)
			}
		case t.punct(",") && depth == 1:
			out = append(out, cur)
			cur = nil
			continue
		}
		cur = append(cur, t)
	}
	return append(out, cur)
}

// untilComma consumes tokens up to a top-level comma or the end, and
// reports whether a comma (another action or object) follows.
func (p *parser) untilComma() ([]Token, bool) {
	var (
		cur   []Token
		depth int
	)
	for ; !p.done(); p.i++ {
		t := p.peek(0)
		switch {
		case t.punct("("):
			depth++
		case t.punct(")"):
			depth--
		case t.punct(",") && depth == 0:
			return cur, true
		}
		cur = append(cur, t)
	}
	return cur, false
}

// column is what columnDef found in "name type [constraints]".
type column struct {
	name                string // "" for a table constraint
	array, serial       bool
	notNull, hasDefault bool
	constraints         []string // PRIMARY KEY, UNIQUE, REFERENCES, CHECK, GENERATED
}

// columnConstraintWords start the column constraints listed in
// column.constraints, mapped to how messages name them.
var columnConstraintWords = map[string]string{
	"primary": "PRIMARY KEY", "unique": "UNIQUE", "references": "REFERENCES",
	"check": "CHECK", "generated": "GENERATED",
}

// columnStopWords end a column's type and start its constraints.
var columnStopWords = map[string]bool{
	"not": true, "null": true, "default": true, "primary": true, "unique": true,
	"check": true, "references": true, "constraint": true, "generated": true,
	"collate": true, "deferrable": true, "initially": true, "compression": true,
	"storage": true,
}

var serialTypes = map[string]bool{
	"serial": true, "serial2": true, "serial4": true, "serial8": true,
	"smallserial": true, "bigserial": true,
}

func columnDef(el []Token) column {
	if len(el) == 0 {
		return column{}
	}
	if el[0].Kind == Word && tableConstraintWords[el[0].Value] {
		return column{}
	}
	if el[0].Kind != Word && el[0].Kind != QuotedIdent {
		return column{}
	}
	col := column{name: el[0].Text}
	inType, depth := true, 0
	for k := 1; k < len(el); k++ {
		t := el[k]
		switch {
		case t.punct("("):
			depth++
		case t.punct(")"):
			depth--
		}
		if depth > 0 {
			continue
		}
		if inType && t.Kind == Word && columnStopWords[t.Value] {
			inType = false
		}
		if inType {
			if t.punct("[") || t.is("array") {
				col.array = true
			}
			if t.Kind == Word && serialTypes[t.Value] {
				col.serial = true
			}
			continue
		}
		switch {
		case t.is("not") && k+1 < len(el) && el[k+1].is("null"):
			col.notNull = true
		case t.is("default"):
			col.hasDefault = true
		case t.Kind == Word && columnConstraintWords[t.Value] != "":
			col.constraints = append(col.constraints, columnConstraintWords[t.Value])
		}
	}
	return col
}
