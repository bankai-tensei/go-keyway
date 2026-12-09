// Package names is the single source of every name the generators derive
// from a snake_case spec name (db/dynamo/*.yaml, `gen resource` names and
// --fields): Go identifiers (url → URL, user_id → UserID, read_at →
// ReadAt), singular forms (notes → note), and the model names sqlc derives
// from table names.
//
// The Go spelling must match what oapi-codegen (name-normalizer:
// ToCamelCaseWithInitialisms) and sqlc (initialisms in sqlc.yaml) generate
// for the same property or column, because hand-written and generated code
// assign between those types field by field. agreement_test.go runs both
// tools on awkward names and checks that they agree with Go.
package names

import (
	"regexp"
	"strings"

	"github.com/jinzhu/inflection"
)

// snake is the only accepted spelling of a spec name: lower-case words
// separated by single underscores; each word is letters optionally followed
// by digits (utf8, v2, ip4 — not a1b). Digits inside a word are spelled
// differently by oapi-codegen (A1B) and sqlc (A1b), so they are rejected.
var snake = regexp.MustCompile(`^[a-z]+[0-9]*(_[a-z]+[0-9]*)*$`)

// SnakePattern is the pattern IsSnake checks, for error messages.
const SnakePattern = `^[a-z]+[0-9]*(_[a-z]+[0-9]*)*$`

// IsSnake reports whether s is a valid spec name.
func IsSnake(s string) bool { return snake.MatchString(s) }

// initialismList is oapi-codegen's built-in initialism list
// (pkg/codegen/utils.go, initialismsList), lower-cased. sqlc.yaml's
// `initialisms` is the same list, so all three spell names identically.
var initialismList = []string{
	"acl", "api", "ascii", "cpu", "css", "dns", "eof", "guid", "html", "http",
	"https", "id", "ip", "json", "qps", "ram", "rpc", "sla", "smtp", "sql",
	"ssh", "tcp", "tls", "ttl", "udp", "ui", "gid", "uid", "uuid", "uri",
	"url", "utf8", "vm", "xml", "xmpp", "xsrf", "xss", "sip", "rtp", "amqp",
	"db", "ts",
}

var initialisms = func() map[string]bool {
	m := make(map[string]bool, len(initialismList))
	for _, w := range initialismList {
		m[w] = true
	}
	return m
}()

// Initialisms returns the initialism list (lower case), for configuration
// checks.
func Initialisms() []string { return append([]string(nil), initialismList...) }

// Go returns the exported Go identifier for a snake_case name:
// "read_at" → "ReadAt", "url" → "URL", "owner_id" → "OwnerID".
func Go(s string) string {
	var b strings.Builder
	for w := range strings.SplitSeq(s, "_") {
		if w == "" {
			continue
		}
		if initialisms[w] {
			b.WriteString(strings.ToUpper(w))
			continue
		}
		b.WriteString(strings.ToUpper(w[:1]))
		b.WriteString(w[1:])
	}
	return b.String()
}

// LowerGo returns the unexported Go identifier for a snake_case name: the
// first word in lower case (initialisms too), the rest as in Go:
// "note" → "note", "api_key" → "apiKey", "url_id" → "urlID".
func LowerGo(s string) string {
	first, rest, _ := strings.Cut(s, "_")
	if rest == "" {
		return first
	}
	return first + Go(rest)
}

// Human returns the name as words for comments and descriptions:
// "user_profile" → "user profile".
func Human(s string) string { return strings.ReplaceAll(s, "_", " ") }

// Article returns "a" or "an" for a word (by its first letter, with the
// common "u" exceptions: a user, a unit, an update).
func Article(word string) string {
	switch {
	case word == "":
		return "a"
	case strings.ContainsRune("aeio", rune(word[0])):
		return "an"
	case word[0] == 'u' && !strings.HasPrefix(word, "uni") && !strings.HasPrefix(word, "us") && !strings.HasPrefix(word, "ut"):
		return "an"
	}
	return "a"
}

// Singular returns the singular of a plural snake_case resource name, and
// whether it could be derived safely. Only the last word is inflected
// (user_profiles → user_profile). Derivation uses the same inflection rules
// as sqlc (so for most names the sqlc model name agrees, see SQLCModel), and
// is "safe" only when the result differs from the input and pluralizes back
// to it. Otherwise (news, series, data) the caller must ask for an explicit
// singular.
func Singular(plural string) (string, bool) {
	prefix, last := "", plural
	if i := strings.LastIndexByte(plural, '_'); i >= 0 {
		prefix, last = plural[:i+1], plural[i+1:]
	}
	one := sqlcSingular(last)
	if one == last || one == "" || inflection.Plural(one) != last || !IsSnake(one) {
		return "", false
	}
	return prefix + one, true
}

// Plural returns the plural of a singular snake_case name (last word
// inflected), and whether name looks singular: its plural differs and
// Singular derives name back from it. Used to suggest the plural when a
// singular is passed where the plural belongs.
func Plural(name string) (string, bool) {
	prefix, last := "", name
	if i := strings.LastIndexByte(name, '_'); i >= 0 {
		prefix, last = name[:i+1], name[i+1:]
	}
	many := prefix + inflection.Plural(last)
	if back, ok := Singular(many); !ok || back != name {
		return "", false
	}
	return many, true
}

// SQLCModel returns the Go name of the model struct sqlc generates for a
// table (sqlc internal/codegen/golang: StructName(inflection.Singular(table))
// with the initialisms of sqlc.yaml). It can differ from Go(singular) when
// the singular was given explicitly, so pg templates use this name.
func SQLCModel(table string) string {
	return Go(sqlcSingular(table))
}

// sqlcSingular is sqlc's internal/inflection.Singular (v1.31.1): upstream
// jinzhu/inflection plus sqlc's manual fixes, applied to the whole name.
func sqlcSingular(s string) string {
	switch strings.ToLower(s) {
	case "campus", "meta", "metadata":
		return s
	case "calories":
		return "calorie"
	case "waves":
		return "wave"
	}
	return inflection.Singular(s)
}

// goKeywords and predeclared cannot be used as unexported identifiers
// derived from a resource name (the service has a method named after the
// singular, e.g. `func (in NoteInput) note(...)`).
var goKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
}

var predeclared = map[string]bool{
	"any": true, "bool": true, "byte": true, "comparable": true, "complex64": true,
	"complex128": true, "error": true, "float32": true, "float64": true, "int": true,
	"int8": true, "int16": true, "int32": true, "int64": true, "rune": true,
	"string": true, "uint": true, "uint8": true, "uint16": true, "uint32": true,
	"uint64": true, "uintptr": true, "true": true, "false": true, "iota": true,
	"nil": true, "append": true, "cap": true, "clear": true, "close": true,
	"complex": true, "copy": true, "delete": true, "imag": true, "len": true,
	"make": true, "max": true, "min": true, "new": true, "panic": true,
	"print": true, "println": true, "real": true, "recover": true,
}

// IsGoReserved reports whether s is a Go keyword or predeclared identifier.
func IsGoReserved(s string) bool { return goKeywords[s] || predeclared[s] }

// pgReserved are PostgreSQL's reserved key words (both "reserved" and
// "reserved (can be function or type)" in the PostgreSQL 16 key word
// appendix). They cannot be unquoted table or column names, and the
// generated SQL does not quote identifiers.
var pgReserved = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`all analyse analyze and any array as asc asymmetric
		authorization binary both case cast check collate collation column concurrently
		constraint create cross current_catalog current_date current_role current_schema
		current_time current_timestamp current_user default deferrable desc distinct do
		else end except false fetch for foreign freeze from full grant group having ilike
		in initially inner intersect into is isnull join lateral leading left like limit
		localtime localtimestamp natural not notnull null offset on only or order outer
		overlaps placing primary references returning right select session_user similar
		some symmetric system_user table tablesample then to trailing true union unique
		user using variadic verbose when where window with`) {
		pgReserved[w] = true
	}
}

// IsSQLReserved reports whether s is a PostgreSQL reserved key word.
func IsSQLReserved(s string) bool { return pgReserved[s] }
