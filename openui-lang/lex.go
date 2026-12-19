package openuilang

import (
	"strings"
	"unicode/utf16"
)

// tokKind is the kind of a token (spec §1.3).
type tokKind uint8

const (
	tokNewline tokKind = iota
	tokLParen
	tokRParen
	tokLBrack
	tokRBrack
	tokLBrace
	tokRBrace
	tokComma
	tokColon
	tokEquals
	tokTrue
	tokFalse
	tokNull
	tokEOF
	tokStr
	tokNum
	tokIdent // a name starting lowercase or with _: a reference
	tokType  // a name starting uppercase: a component name or a reference
	tokState // $name; text keeps the $
	tokAt    // @name; text drops the @
	tokDot
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokPercent
	tokEqEq
	tokNotEq
	tokGt
	tokLt
	tokGe
	tokLe
	tokAnd
	tokOr
	tokNot
	tokQuestion
)

// token is a lexed token. text holds a string's value or a name; num holds
// a number's value; start is the byte offset in the source.
type token struct {
	kind  tokKind
	text  string
	num   float64
	start int
}

// singleTok returns the kind of a one-character token that never combines
// with the next character.
func singleTok(c byte) (tokKind, bool) {
	switch c {
	case '\n':
		return tokNewline, true
	case '(':
		return tokLParen, true
	case ')':
		return tokRParen, true
	case '[':
		return tokLBrack, true
	case ']':
		return tokRBrack, true
	case '{':
		return tokLBrace, true
	case '}':
		return tokRBrace, true
	case ',':
		return tokComma, true
	case ':':
		return tokColon, true
	case '.':
		return tokDot, true
	case '?':
		return tokQuestion, true
	case '+':
		return tokPlus, true
	case '*':
		return tokStar, true
	case '%':
		return tokPercent, true
	}
	return 0, false
}

// pairTok returns the kinds of a character alone and followed by =:
// = and ==, ! and !=, > and >=, < and <=.
func pairTok(c byte) (alone, withEq tokKind, ok bool) {
	switch c {
	case '=':
		return tokEquals, tokEqEq, true
	case '!':
		return tokNot, tokNotEq, true
	case '>':
		return tokGt, tokGe, true
	case '<':
		return tokLt, tokLe, true
	}
	return 0, 0, false
}

func isDigit(c byte) bool     { return c >= '0' && c <= '9' }
func isWordStart(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func isWord(c byte) bool      { return isWordStart(c) || isDigit(c) }

// tokenize returns the tokens of src, ending with tokEOF. Lexing never
// fails: a character that matches no rule is skipped (spec §1.3). Every
// decision is on an ASCII byte, so walking bytes rather than UTF-16 units,
// as lang-core does, splits no token differently.
func tokenize(src string) []token {
	return appendTokens(make([]token, 0, len(src)/4+1), src)
}

// appendTokens lets a stream reuse lexer storage. Syntax nodes keep token
// values, not pointers into the token buffer.
func appendTokens(toks []token, src string) []token {
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		start := i
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if k, ok := singleTok(c); ok {
			toks = append(toks, token{kind: k, start: start})
			i++
			continue
		}
		next := byte(0)
		if i+1 < n {
			next = src[i+1]
		}
		if alone, withEq, ok := pairTok(c); ok {
			if next == '=' {
				toks = append(toks, token{kind: withEq, start: start})
				i += 2
				continue
			}
			toks = append(toks, token{kind: alone, start: start})
			i++
			continue
		}
		switch {
		case c == '&' || c == '|':
			// A single & or | means && or || (spec §1.3).
			k := tokAnd
			if c == '|' {
				k = tokOr
			}
			toks = append(toks, token{kind: k, start: start})
			i++
			if next == c {
				i++
			}
		case c == '#' || c == '/' && next == '/':
			i = lineEnd(src, i)
		case c == '/':
			toks = append(toks, token{kind: tokSlash, start: start})
			i++
		case c == '"':
			var text string
			text, i = lexDoubleQuoted(src, i)
			toks = append(toks, token{kind: tokStr, text: text, start: start})
		case c == '\'':
			var text string
			text, i = lexSingleQuoted(src, i)
			toks = append(toks, token{kind: tokStr, text: text, start: start})
		case c == '-' && (!isDigit(next) || afterValue(toks)):
			toks = append(toks, token{kind: tokMinus, start: start})
			i++
		case c == '-' || isDigit(c):
			i = numberEnd(src, i)
			toks = append(toks, token{kind: tokNum, num: stringToNumber(src[start:i]), start: start})
		case c == '$' && isWordStart(next):
			i = wordEnd(src, i+1)
			toks = append(toks, token{kind: tokState, text: src[start:i], start: start})
		case c == '@' && isWordStart(next):
			i = wordEnd(src, i+1)
			toks = append(toks, token{kind: tokAt, text: src[start+1 : i], start: start})
		case isWordStart(c):
			i = wordEnd(src, i)
			toks = append(toks, wordToken(src[start:i], start))
		default:
			i++
		}
	}
	return append(toks, token{kind: tokEOF, start: n})
}

func lineEnd(src string, i int) int {
	if j := strings.IndexByte(src[i:], '\n'); j >= 0 {
		return i + j
	}
	return len(src)
}

func wordEnd(src string, i int) int {
	for i < len(src) && isWord(src[i]) {
		i++
	}
	return i
}

func digitsEnd(src string, i int) int {
	for i < len(src) && isDigit(src[i]) {
		i++
	}
	return i
}

func wordToken(w string, start int) token {
	switch w {
	case "true":
		return token{kind: tokTrue, start: start}
	case "false":
		return token{kind: tokFalse, start: start}
	case "null":
		return token{kind: tokNull, start: start}
	}
	if w[0] >= 'A' && w[0] <= 'Z' {
		return token{kind: tokType, text: w, start: start}
	}
	return token{kind: tokIdent, text: w, start: start}
}

// afterValue reports whether the last token ends a value, which makes a
// following - a subtraction rather than a negative number (spec §1.3). A }
// is not a value here, as in lang-core.
func afterValue(toks []token) bool {
	if len(toks) == 0 {
		return false
	}
	switch toks[len(toks)-1].kind {
	case tokNum, tokStr, tokIdent, tokType, tokRParen, tokRBrack,
		tokTrue, tokFalse, tokNull, tokState, tokAt:
		return true
	default:
		return false
	}
}

// numberEnd scans -?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]*)?. An e is always an
// exponent marker, even with no digits after it (spec §1.3); such a token
// reads as NaN, as Number("1e") does.
func numberEnd(src string, i int) int {
	if src[i] == '-' {
		i++
	}
	i = digitsEnd(src, i)
	if i+1 < len(src) && src[i] == '.' && isDigit(src[i+1]) {
		i = digitsEnd(src, i+1)
	}
	if i < len(src) && (src[i] == 'e' || src[i] == 'E') {
		i++
		if i < len(src) && (src[i] == '+' || src[i] == '-') {
			i++
		}
		i = digitsEnd(src, i)
	}
	return i
}

// lexDoubleQuoted reads the "…" string at src[start], returning its value and
// the offset after it. The value is what JSON.parse makes of the text, an
// unterminated string being closed first (spec §4); when JSON refuses it,
// the text without its quotes, as lang-core falls back to.
func lexDoubleQuoted(src string, start int) (string, int) {
	i := start + 1
	for i < len(src) && src[i] != '"' {
		if src[i] == '\\' {
			i++
		}
		i++
	}
	end := min(i, len(src))
	inner := src[start+1 : end]
	if end < len(src) {
		end++ // the closing quote
	}
	if s, ok := decodeJSONString(inner); ok {
		return s, end
	}
	// raw.replace(/^"|"$/g, ""): the opening quote and a last quote.
	return strings.TrimSuffix(src[start+1:end], `"`), end
}

// decodeJSONString decodes the body of a JSON string literal. It fails on
// a raw control character or a bad escape, as JSON.parse does. A lone
// surrogate escape becomes U+FFFD, since a Go string cannot hold one.
func decodeJSONString(s string) (string, bool) {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == '\\' }) {
		return s, true
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x20 {
			return "", false
		}
		if c != '\\' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 == len(s) {
			return "", false
		}
		if e := jsonEscape(s[i+1]); e != 0 {
			b.WriteByte(e)
			i += 2
			continue
		}
		r, ok := hexEscape(s, i)
		if !ok {
			return "", false
		}
		i += 6
		if utf16.IsSurrogate(r) {
			if lo, ok := hexEscape(s, i); ok {
				if pair := utf16.DecodeRune(r, lo); pair != '\uFFFD' {
					r = pair
					i += 6
				}
			}
		}
		b.WriteRune(r)
	}
	return b.String(), true
}

// jsonEscape returns the character a one-letter JSON escape stands for, or
// 0 when c is not one.
func jsonEscape(c byte) byte {
	switch c {
	case '"', '\\', '/':
		return c
	case 'b':
		return '\b'
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	}
	return 0
}

// hexEscape reads a \uXXXX escape at s[i].
func hexEscape(s string, i int) (rune, bool) {
	if i+6 > len(s) || s[i] != '\\' || s[i+1] != 'u' {
		return 0, false
	}
	var r rune
	for _, c := range []byte(s[i+2 : i+6]) {
		var d byte
		switch {
		case isDigit(c):
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		default:
			return 0, false
		}
		r = r<<4 | rune(d)
	}
	return r, true
}

// lexSingleQuoted reads the '…' string at src[i], returning its value and
// the offset after it. Only \n and \t are translated; any other escaped
// character is kept as is (spec §1.3).
func lexSingleQuoted(src string, i int) (string, int) {
	i++
	run := i
	var b strings.Builder
	escaped := false
	for i < len(src) {
		switch src[i] {
		case '\'':
			return singleQuoted(&b, escaped, src[run:i]), i + 1
		case '\\':
			escaped = true
			b.WriteString(src[run:i])
			i++
			if i < len(src) {
				b.WriteByte(singleEscape(src[i]))
				i++
			}
			run = i
		default:
			i++
		}
	}
	return singleQuoted(&b, escaped, src[run:i]), i
}

func singleQuoted(b *strings.Builder, escaped bool, tail string) string {
	if !escaped {
		return tail
	}
	b.WriteString(tail)
	return b.String()
}

func singleEscape(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	}
	return c
}
