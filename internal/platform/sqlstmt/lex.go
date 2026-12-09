// Package sqlstmt splits and classifies Postgres DDL statements. It is the
// single classifier shared by the migration driver (internal/platform/
// pgmigrate, which rewrites CREATE INDEX to CREATE INDEX ASYNC on Aurora
// DSQL) and the migration linter (tools/lint/migrationlint), so the two can
// never disagree about what a statement is.
//
// It is a lexer plus a shallow recognizer for the few statement shapes
// migrations may use, not a SQL parser. The lexer understands -- and
// nested /* */ comments, "quoted identifiers", 'string literals' (including
// E'...' escapes), $tag$dollar quoting$tag$ and $1 parameters, so a ; or a
// keyword inside any of them is never mistaken for a statement boundary or
// a keyword.
package sqlstmt

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind is the lexical class of a Token.
type TokenKind int

const (
	// Word is an unquoted identifier or keyword. Value is lower-cased.
	Word TokenKind = iota
	// QuotedIdent is a "quoted identifier". Value is the unescaped name.
	QuotedIdent
	// String is a string constant: '...', E'...' or $tag$...$tag$.
	String
	// Number is a numeric constant.
	Number
	// Param is a positional parameter such as $1.
	Param
	// Punct is any other single character: ( ) , ; . [ ] : = and so on.
	Punct
)

// Token is one lexical token. Pos and End are byte offsets into the source.
type Token struct {
	Kind  TokenKind
	Text  string // exactly as written
	Value string // see TokenKind
	Pos   int
	End   int
}

// is reports whether t is the unquoted keyword kw (lower case).
func (t Token) is(kw string) bool { return t.Kind == Word && t.Value == kw }

// punct reports whether t is the punctuation character c.
func (t Token) punct(c string) bool { return t.Kind == Punct && t.Text == c }

// Statement is one ;-terminated statement.
type Statement struct {
	// Text is the statement from its first token to its last, without the
	// terminating semicolon and without leading or trailing comments.
	Text string
	// Pos is the byte offset of Text in the source.
	Pos int
	// Line is the 1-based source line of the first token.
	Line int
	// Tokens are the statement's tokens (comments removed). Their Pos and
	// End are offsets into the source, not into Text.
	Tokens []Token
}

// Split splits src into statements. Empty statements (a lone ";" or only
// comments) are dropped. An unterminated comment, string, quoted
// identifier or dollar quote is an error.
func Split(src string) ([]Statement, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	var (
		out []Statement
		cur []Token
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		first, last := cur[0], cur[len(cur)-1]
		out = append(out, Statement{
			Text:   src[first.Pos:last.End],
			Pos:    first.Pos,
			Line:   1 + strings.Count(src[:first.Pos], "\n"),
			Tokens: cur,
		})
		cur = nil
	}
	for _, t := range toks {
		if t.punct(";") {
			flush()
			continue
		}
		cur = append(cur, t)
	}
	flush()
	return out, nil
}

func lex(src string) ([]Token, error) {
	var toks []Token
	i := 0
	errAt := func(pos int, format string, args ...any) error {
		line := 1 + strings.Count(src[:pos], "\n")
		return fmt.Errorf("line %d: "+format, append([]any{line}, args...)...)
	}
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++

		case strings.HasPrefix(src[i:], "--"):
			if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
				i += j + 1
			} else {
				i = len(src)
			}

		case strings.HasPrefix(src[i:], "/*"):
			// Postgres block comments nest.
			start, depth := i, 0
			for {
				switch {
				case i >= len(src):
					return nil, errAt(start, "unterminated /* comment")
				case strings.HasPrefix(src[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(src[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
				if depth == 0 {
					break
				}
			}

		case c == '\'':
			end, err := scanQuoted(src, i, '\'', false)
			if err != nil {
				return nil, errAt(i, "unterminated string literal")
			}
			toks = append(toks, Token{Kind: String, Text: src[i:end], Value: src[i:end], Pos: i, End: end})
			i = end

		case (c == 'e' || c == 'E') && i+1 < len(src) && src[i+1] == '\'':
			end, err := scanQuoted(src, i+1, '\'', true)
			if err != nil {
				return nil, errAt(i, "unterminated string literal")
			}
			toks = append(toks, Token{Kind: String, Text: src[i:end], Value: src[i:end], Pos: i, End: end})
			i = end

		case c == '"':
			end, err := scanQuoted(src, i, '"', false)
			if err != nil {
				return nil, errAt(i, "unterminated quoted identifier")
			}
			name := strings.ReplaceAll(src[i+1:end-1], `""`, `"`)
			toks = append(toks, Token{Kind: QuotedIdent, Text: src[i:end], Value: name, Pos: i, End: end})
			i = end

		case c == '$':
			if j := i + 1; j < len(src) && isDigit(src[j]) {
				for j < len(src) && isDigit(src[j]) {
					j++
				}
				toks = append(toks, Token{Kind: Param, Text: src[i:j], Value: src[i:j], Pos: i, End: j})
				i = j
				continue
			}
			if tag, ok := dollarTag(src[i:]); ok {
				body := strings.Index(src[i+len(tag):], tag)
				if body < 0 {
					return nil, errAt(i, "unterminated dollar-quoted string %s", tag)
				}
				end := i + len(tag) + body + len(tag)
				toks = append(toks, Token{Kind: String, Text: src[i:end], Value: src[i:end], Pos: i, End: end})
				i = end
				continue
			}
			toks = append(toks, Token{Kind: Punct, Text: "$", Value: "$", Pos: i, End: i + 1})
			i++

		case isIdentStart(src, i):
			j := i
			for j < len(src) && isIdentCont(src, j) {
				_, size := utf8.DecodeRuneInString(src[j:])
				j += size
			}
			toks = append(toks, Token{Kind: Word, Text: src[i:j], Value: strings.ToLower(src[i:j]), Pos: i, End: j})
			i = j

		case isDigit(c) || (c == '.' && i+1 < len(src) && isDigit(src[i+1])):
			j := i
			for j < len(src) && (isDigit(src[j]) || src[j] == '.' || src[j] == '_' ||
				((src[j] == 'e' || src[j] == 'E') && j+1 < len(src) && (isDigit(src[j+1]) || src[j+1] == '+' || src[j+1] == '-')) ||
				((src[j] == '+' || src[j] == '-') && j > i && (src[j-1] == 'e' || src[j-1] == 'E'))) {
				j++
			}
			toks = append(toks, Token{Kind: Number, Text: src[i:j], Value: src[i:j], Pos: i, End: j})
			i = j

		default:
			_, size := utf8.DecodeRuneInString(src[i:])
			toks = append(toks, Token{Kind: Punct, Text: src[i : i+size], Value: src[i : i+size], Pos: i, End: i + size})
			i += size
		}
	}
	return toks, nil
}

// scanQuoted returns the offset just past the closing quote of the quoted
// token starting at src[start] == q. A doubled quote is an escaped quote;
// with backslash set (E'...'), a backslash escapes the next byte.
func scanQuoted(src string, start int, q byte, backslash bool) (int, error) {
	for i := start + 1; i < len(src); i++ {
		switch src[i] {
		case '\\':
			if backslash {
				i++
			}
		case q:
			if i+1 < len(src) && src[i+1] == q {
				i++
				continue
			}
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("unterminated")
}

// dollarTag returns the opening tag ($$ or $name$) at the start of s.
func dollarTag(s string) (string, bool) {
	for j := 1; j < len(s); j++ {
		switch c := s[j]; {
		case c == '$':
			return s[:j+1], true
		case c == '_' || c >= 0x80 || unicode.IsLetter(rune(c)) || (j > 1 && isDigit(c)):
		default:
			return "", false
		}
	}
	return "", false
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentStart(src string, i int) bool {
	r, _ := utf8.DecodeRuneInString(src[i:])
	return r == '_' || unicode.IsLetter(r)
}

func isIdentCont(src string, i int) bool {
	r, _ := utf8.DecodeRuneInString(src[i:])
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
