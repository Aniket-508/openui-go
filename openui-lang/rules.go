package openuilang

import (
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// An input's validation rules (spec §5.4), such as
// { required: true, email: true, maxLength: 80 }, checked as lang-core's
// utils/validation.ts checks them.

// rule is one validation rule. arg is nil for a rule given as true.
type rule struct {
	kind string
	arg  Value
}

// parseRules reads a rules object, in key order. Rules set to false or null
// are skipped; anything but an object has no rules.
func parseRules(v Value) []rule {
	m, ok := v.(*Map)
	if !ok {
		return nil
	}
	rules := make([]rule, 0, m.Len())
	for kind, arg := range m.All() {
		switch arg {
		case nil, Bool(false):
			continue
		case Bool(true):
			arg = nil
		}
		rules = append(rules, rule{kind, arg})
	}
	return rules
}

// checkRules checks v against rules in order and returns the first failing
// rule's message. Unknown rules are skipped.
func checkRules(v Value, rules []rule) (msg string, failed bool) {
	for _, r := range rules {
		if msg = checkRule(v, r); msg != "" {
			return msg, true
		}
	}
	return "", false
}

func checkRule(v Value, r rule) string {
	if r.kind == "required" {
		return checkRequired(v)
	}
	// Every rule but required skips empty values.
	if empty(v) {
		return ""
	}
	switch r.kind {
	case "email":
		if s, ok := v.(String); !ok || !isEmail(string(s)) {
			return "Please enter a valid email"
		}
	case "url":
		if s, ok := v.(String); !ok || !isAbsoluteURL(string(s)) {
			return "Please enter a valid URL"
		}
	case "numeric":
		if !isNumeric(v) {
			return "Must be a number"
		}
	case "min", "max":
		return checkBound(r.kind, v, jsNumber(r.arg))
	case "minLength", "maxLength":
		if s, ok := v.(String); ok {
			return checkLength(r.kind, float64(utf16Len(string(s))), jsNumber(r.arg))
		}
	case "pattern":
		s, isText := v.(String)
		p, isPattern := r.arg.(String)
		if isText && isPattern {
			if re := compilePattern(string(p)); re != nil && !re.MatchString(string(s)) {
				return "Invalid format"
			}
		}
	}
	return ""
}

// checkRequired fails an empty value, and an object of checkboxes with none
// checked.
func checkRequired(v Value) string {
	if empty(v) {
		return "This field is required"
	}
	m, ok := v.(*Map)
	if !ok || m.Len() == 0 {
		return ""
	}
	for _, item := range m.All() {
		if b, ok := item.(Bool); !ok || bool(b) {
			return ""
		}
	}
	return "At least one option is required"
}

// empty reports a value the rules skip: null, "", an empty list, an object
// with no keys, or form state {value, …} whose value is empty.
func empty(v Value) bool {
	for {
		switch x := v.(type) {
		case nil:
			return true
		case String:
			return x == ""
		case List:
			return len(x) == 0
		case *Map:
			inner, ok := x.Get("value")
			if !ok {
				return x.Len() == 0
			}
			v = inner
		default:
			return false
		}
	}
}

// isEmail is the spec's /^[^\s@]+@[^\s@]+\.[^\s@]+$/ with JavaScript's \s:
// one @ with text before it, a dot inside the domain, and no white space.
func isEmail(s string) bool {
	at := strings.IndexByte(s, '@')
	if at <= 0 || strings.ContainsFunc(s, isJSSpace) {
		return false
	}
	domain := s[at+1:]
	if domain == "" || strings.IndexByte(domain, '@') >= 0 {
		return false
	}
	return strings.LastIndexByte(domain[:len(domain)-1], '.') >= 1
}

// isNumeric passes a number that is not NaN, or a string that is not blank
// and whose parseFloat is not NaN, so "12abc" passes.
func isNumeric(v Value) bool {
	switch v := v.(type) {
	case Number:
		return !math.IsNaN(float64(v))
	case String:
		return !math.IsNaN(parseFloat(string(v))) && jsTrim(string(v)) != ""
	default:
		return false
	}
}

// checkBound is min and max. A value that is not a number passes; a bound
// that is not one (NaN) fails every number, as the JavaScript comparison
// does.
func checkBound(kind string, v Value, bound float64) string {
	n, ok := v.(Number)
	if !ok {
		n = Number(parseFloat(toString(v)))
	}
	switch {
	case math.IsNaN(float64(n)):
		return ""
	case kind == "min" && !(float64(n) >= bound):
		return "Must be at least " + numberToString(bound)
	case kind == "max" && !(float64(n) <= bound):
		return "Must be no more than " + numberToString(bound)
	}
	return ""
}

// checkLength is minLength and maxLength on a length in UTF-16 units.
func checkLength(kind string, n, bound float64) string {
	switch {
	case kind == "minLength" && !(n >= bound):
		return "Must be at least " + numberToString(bound) + " characters"
	case kind == "maxLength" && !(n <= bound):
		return "Must be no more than " + numberToString(bound) + " characters"
	}
	return ""
}

// jsNumber is JavaScript's Number(v) for a rule argument; nil stands for an
// argument given as true, which is undefined there, so NaN.
func jsNumber(v Value) float64 {
	switch v := v.(type) {
	case Number:
		return float64(v)
	case Bool:
		return float64(boolNumber(v))
	default:
		return stringToNumber(toString(v))
	}
}

// maxPatterns bounds the compiled-pattern cache. Patterns come from model
// output, so the cache must not grow without limit.
const maxPatterns = 256

var patterns struct {
	sync.Mutex
	m map[string]*regexp.Regexp
}

// compilePattern compiles an ECMAScript pattern (no flags) for Go, cached.
// It returns nil for a pattern that is invalid in ECMAScript, or that RE2
// cannot express (lookaround, backreferences): lang-core's pattern rule
// passes when new RegExp throws, and such a pattern is treated the same way,
// so it never fails a value.
//
// RE2 matches code points where ECMAScript without the u flag matches
// UTF-16 units, so ".", "[^…]" and counted repeats see a character outside
// the Basic Multilingual Plane as one character, not two.
func compilePattern(p string) *regexp.Regexp {
	patterns.Lock()
	re, ok := patterns.m[p]
	patterns.Unlock()
	if ok {
		return re
	}
	if src, ok := translatePattern(p); ok {
		re, _ = regexp.Compile(src)
	}
	patterns.Lock()
	if len(patterns.m) >= maxPatterns || patterns.m == nil {
		patterns.m = make(map[string]*regexp.Regexp)
	}
	patterns.m[p] = re
	patterns.Unlock()
	return re
}

// JavaScript's \s and \S as RE2 class contents. RE2's own \s lacks \v and
// the Unicode spaces.
const (
	jsSpaceClass    = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	jsNonSpaceClass = `\x00-\x08\x0e-\x1f\x21-\x{9f}\x{a1}-\x{167f}\x{1681}-\x{1fff}\x{200b}-\x{2027}` +
		`\x{202a}-\x{202e}\x{2030}-\x{205e}\x{2060}-\x{2fff}\x{3001}-\x{fefe}\x{ff00}-\x{10ffff}`
)

// translatePattern rewrites an ECMAScript pattern (no flags, Annex B
// syntax) as RE2 syntax with the same meaning. ok is false when it uses
// something RE2 lacks, or legacy syntax whose meaning depends on the rest of
// the pattern (octal escapes, \k).
func translatePattern(p string) (string, bool) {
	var b strings.Builder
	b.Grow(len(p) + 16)
	inClass := false
	for i := 0; i < len(p); {
		c := p[i]
		switch {
		case c == '\\':
			n, ok := translateEscape(&b, p[i:], inClass)
			if !ok {
				return "", false
			}
			i += n
			continue
		case inClass && c == ']':
			inClass = false
		case inClass && c == '[':
			// ECMAScript has no nested or POSIX classes: "[" is literal.
			b.WriteString(`\[`)
			i++
			continue
		case inClass:
		case c == '[':
			switch {
			case strings.HasPrefix(p[i:], "[]"):
				b.WriteString(`[^\x00-\x{10ffff}]`)
				i += 2
				continue
			case strings.HasPrefix(p[i:], "[^]"):
				b.WriteString(`[\x00-\x{10ffff}]`)
				i += 3
				continue
			}
			inClass = true
			if strings.HasPrefix(p[i:], "[^") {
				b.WriteString("[^")
				i += 2
				continue
			}
		case c == '.':
			b.WriteString(`[^\n\r\x{2028}\x{2029}]`)
			i++
			continue
		case (c == '^' || c == '$') && quantified(p[i+1:]):
			// ECMAScript cannot repeat an assertion; RE2 can.
			return "", false
		case c == '(' && strings.HasPrefix(p[i:], "(?"):
			// Only non-capturing and named groups; not lookaround, and not
			// the inline flags RE2 has and ECMAScript lacks.
			rest := p[i+2:]
			if !strings.HasPrefix(rest, ":") && (!strings.HasPrefix(rest, "<") ||
				strings.HasPrefix(rest, "<=") || strings.HasPrefix(rest, "<!")) {
				return "", false
			}
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), true
}

// translateEscape writes the RE2 form of the escape that p starts with and
// returns its length.
func translateEscape(b *strings.Builder, p string, inClass bool) (int, bool) {
	if len(p) < 2 {
		return 0, false
	}
	e := p[1]
	switch e {
	case 'd', 'D', 'w', 'W', 'f', 'n', 'r', 't', 'v':
		b.WriteString(p[:2])
	case 's', 'S':
		class := jsSpaceClass
		if e == 'S' {
			class = jsNonSpaceClass
		}
		if inClass {
			b.WriteString(class)
		} else {
			b.WriteString("[" + class + "]")
		}
	case 'b', 'B':
		switch {
		case !inClass && quantified(p[2:]):
			return 0, false
		case !inClass:
			b.WriteString(p[:2])
		case e == 'b':
			b.WriteString(`\x08`)
		default:
			b.WriteByte('B')
		}
	case '0':
		if len(p) > 2 && p[2] >= '0' && p[2] <= '9' {
			return 0, false
		}
		b.WriteString(`\x00`)
	case '1', '2', '3', '4', '5', '6', '7', '8', '9', 'k':
		return 0, false
	case 'c':
		if len(p) < 3 || !isASCIILetter(p[2]) {
			return 0, false
		}
		writeCodePoint(b, rune(p[2]%32))
		return 3, true
	case 'x':
		if n, ok := hexValue(p[2:], 2); ok {
			writeCodePoint(b, rune(n))
			return 4, true
		}
		b.WriteByte('x')
	case 'u':
		return translateUnicodeEscape(b, p)
	default:
		r, size := utf8.DecodeRuneInString(p[1:])
		// Any other escaped character stands for itself.
		b.WriteString(regexp.QuoteMeta(string(r)))
		return 1 + size, true
	}
	return 2, true
}

// quantified reports a quantifier, or a "{" that may start one, at the start
// of s.
func quantified(s string) bool {
	return s != "" && strings.IndexByte("*+?{", s[0]) >= 0
}

// translateUnicodeEscape handles \uXXXX, joining a surrogate pair written as
// two escapes. A lone surrogate has no code point to match.
func translateUnicodeEscape(b *strings.Builder, p string) (int, bool) {
	n, ok := hexValue(p[2:], 4)
	if !ok {
		b.WriteByte('u')
		return 2, true
	}
	r := rune(n)
	if utf16.IsSurrogate(r) {
		if r >= 0xdc00 || !strings.HasPrefix(p[6:], `\u`) {
			return 0, false
		}
		low, ok := hexValue(p[8:], 4)
		if !ok || low < 0xdc00 || low > 0xdfff {
			return 0, false
		}
		writeCodePoint(b, utf16.DecodeRune(r, rune(low)))
		return 12, true
	}
	writeCodePoint(b, r)
	return 6, true
}

func writeCodePoint(b *strings.Builder, r rune) {
	b.WriteString(`\x{`)
	b.WriteString(strconv.FormatInt(int64(r), 16))
	b.WriteByte('}')
}

// hexValue reads exactly n hex digits from the start of s.
func hexValue(s string, n int) (int, bool) {
	if len(s) < n {
		return 0, false
	}
	v := 0
	for i := range n {
		d := hexDigit(s[i])
		if d < 0 {
			return 0, false
		}
		v = v*16 + d
	}
	return v, true
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func isASCIILetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// isAbsoluteURL is the url rule: an absolute URL with a scheme and a host
// (spec §5.4). It follows the WHATWG URL parser that lang-core's new URL()
// runs, so a URL passes exactly when that parser accepts it and gives it a
// non-empty host, with two differences: a URL without a host, such as
// "mailto:a@b.co", fails here as the spec says while new URL() accepts it,
// and a non-ASCII host is accepted without the UTS #46 mapping, which the
// standard library lacks, refusing only characters that map to a space or
// to an ASCII character a host forbids.
func isAbsoluteURL(s string) bool {
	s = strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
	s = dropTabsAndNewlines.Replace(s)
	if s == "" || !isASCIILetter(s[0]) {
		return false
	}
	i := 1
	for i < len(s) && (isASCIILetter(s[i]) || isASCIIDigit(s[i]) || s[i] == '+' || s[i] == '-' || s[i] == '.') {
		i++
	}
	if i == len(s) || s[i] != ':' {
		return false
	}
	rest := s[i+1:]
	switch strings.ToLower(s[:i]) {
	case "http", "https", "ws", "wss", "ftp":
		return validAuthority(strings.TrimLeft(rest, `/\`), true)
	case "file":
		return validFileHost(rest)
	}
	rest, ok := strings.CutPrefix(rest, "//")
	return ok && validAuthority(rest, false)
}

// dropTabsAndNewlines removes what the URL parser ignores anywhere in a URL.
var dropTabsAndNewlines = strings.NewReplacer("\t", "", "\n", "", "\r", "")

// validAuthority checks the authority at the start of s: credentials,
// a non-empty host, and a port. A special scheme also ends it at "\".
func validAuthority(s string, special bool) bool {
	ends := "/?#"
	if special {
		ends = `/?#\`
	}
	if end := strings.IndexAny(s, ends); end >= 0 {
		s = s[:end]
	}
	if at := strings.LastIndexByte(s, '@'); at >= 0 {
		s = s[at+1:]
	}
	host, port := splitHostPort(s)
	if host == "" || !validPort(port) {
		return false
	}
	_, ok := parseHost(host, special)
	return ok
}

// splitHostPort splits at the first ":" outside an IPv6 address's brackets.
func splitHostPort(s string) (host, port string) {
	inBrackets := false
	for i := range len(s) {
		switch s[i] {
		case '[':
			inBrackets = true
		case ']':
			inBrackets = false
		case ':':
			if !inBrackets {
				return s[:i], s[i+1:]
			}
		}
	}
	return s, ""
}

// validPort accepts an empty port or digits up to 65535.
func validPort(port string) bool {
	n := 0
	for i := range len(port) {
		if !isASCIIDigit(port[i]) {
			return false
		}
		if n = n*10 + int(port[i]-'0'); n > 65535 {
			return false
		}
	}
	return true
}

// validFileHost checks a file URL's host: file://host/…, where localhost
// and a Windows drive letter mean no host.
func validFileHost(rest string) bool {
	if len(rest) < 2 || !isSlash(rest[0]) || !isSlash(rest[1]) {
		return false
	}
	rest = rest[2:]
	if end := strings.IndexAny(rest, `/\?#`); end >= 0 {
		rest = rest[:end]
	}
	if rest == "" || len(rest) == 2 && isASCIILetter(rest[0]) && (rest[1] == ':' || rest[1] == '|') {
		return false
	}
	host, ok := parseHost(rest, true)
	return ok && host != "localhost"
}

func isSlash(c byte) bool { return c == '/' || c == '\\' }

// parseHost is the WHATWG host parser's verdict on h. For a special scheme
// it returns the host with ASCII letters lowered.
func parseHost(h string, special bool) (string, bool) {
	if h[0] == '[' {
		if len(h) < 2 || h[len(h)-1] != ']' {
			return "", false
		}
		ip := h[1 : len(h)-1]
		a, err := netip.ParseAddr(ip)
		return h, err == nil && a.Is6() && a.Zone() == "" && !strings.Contains(ip, "%")
	}
	if !special {
		for _, r := range h {
			if forbiddenHost(r) {
				return "", false
			}
		}
		return h, true
	}
	decoded, ok := percentDecode(h)
	if !ok {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(decoded))
	for _, r := range decoded {
		r = mapHostRune(r)
		if r < 0 || forbiddenDomain(r) {
			return "", false
		}
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	host := b.String()
	if endsInNumber(host) && !validIPv4(host) {
		return "", false
	}
	return host, true
}

// percentDecode decodes %XX escapes, leaving malformed ones as they are.
// The bytes must be UTF-8.
func percentDecode(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, utf8.ValidString(s)
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			if n, ok := hexValue(s[i+1:], 2); ok {
				out = append(out, byte(n))
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out), utf8.Valid(out)
}

// mapHostRune approximates the UTS #46 mapping of one host character:
// spaces map to a space, fullwidth ASCII to ASCII, ideographic full stops to
// ".", and controls, U+FFFD and noncharacters are refused (-1).
func mapHostRune(r rune) rune {
	switch {
	case r < utf8.RuneSelf, r == '\ufeff':
		return r
	case isJSSpace(r):
		return ' '
	case r >= 0xff01 && r <= 0xff5e:
		return r - 0xfee0
	case r == '\u3002', r == '\uff61':
		return '.'
	case r < 0xa0, r == utf8.RuneError, r&0xfffe == 0xfffe, r >= 0xfdd0 && r <= 0xfdef:
		return -1
	}
	return r
}

// forbiddenHost reports a forbidden host code point.
func forbiddenHost(r rune) bool {
	switch r {
	case 0, '\t', '\n', '\r', ' ', '#', '/', ':', '<', '>', '?', '@', '[', '\\', ']', '^', '|':
		return true
	}
	return false
}

// forbiddenDomain reports a forbidden domain code point.
func forbiddenDomain(r rune) bool {
	return forbiddenHost(r) || r <= 0x1f || r == '%' || r == 0x7f
}

// endsInNumber is the WHATWG ends-in-a-number checker: a host whose last
// label is a number must be an IPv4 address.
func endsInNumber(host string) bool {
	labels := strings.Split(host, ".")
	if labels[len(labels)-1] == "" {
		if len(labels) == 1 {
			return false
		}
		labels = labels[:len(labels)-1]
	}
	last := labels[len(labels)-1]
	if last != "" && strings.TrimLeft(last, "0123456789") == "" {
		return true
	}
	_, ok := ipv4Number(last)
	return ok
}

// validIPv4 is the WHATWG IPv4 parser's verdict: one to four numbers, each
// but the last below 256, the last filling the bytes that remain.
func validIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	for i, part := range parts {
		n, ok := ipv4Number(part)
		if !ok {
			return false
		}
		if i < len(parts)-1 && n > 255 {
			return false
		}
		if i == len(parts)-1 && n >= 1<<(8*(5-len(parts))) {
			return false
		}
	}
	return true
}

// ipv4Number reads one IPv4 part: 0x-prefixed hex, 0-prefixed octal, or
// decimal. Values past 2^40 saturate, which is already out of range.
func ipv4Number(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	radix := uint64(10)
	switch {
	case len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X'):
		radix, s = 16, s[2:]
	case len(s) >= 2 && s[0] == '0':
		radix, s = 8, s[1:]
	}
	var n uint64
	for i := range len(s) {
		d := hexDigit(s[i])
		if d < 0 || uint64(d) >= radix {
			return 0, false
		}
		n = min(n*radix+uint64(d), 1<<40)
	}
	return n, true
}
