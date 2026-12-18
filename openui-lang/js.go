package openuilang

// The JavaScript rules the language keeps (spec §3.1): ToNumber on strings,
// loose equality, Number::toString, String(), truthiness, Math.round,
// parseFloat and JavaScript's whitespace. Clients in other languages must
// reproduce them so that every client agrees on every value.

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// isJSSpace reports JavaScript WhiteSpace and LineTerminator: what
// String.prototype.trim and Number() skip.
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', '\u00a0', '\u1680', '\u2028', '\u2029',
		'\u202f', '\u205f', '\u3000', '\ufeff':
		return true
	}
	return r >= '\u2000' && r <= '\u200a'
}

// jsTrim is String.prototype.trim.
func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

// jsTrimEnd is String.prototype.trimEnd.
func jsTrimEnd(s string) string { return strings.TrimRightFunc(s, isJSSpace) }

// stringToNumber is ECMA-262 StringToNumber (Number("...")): NaN when the
// text is not a number.
func stringToNumber(s string) float64 {
	t := jsTrim(s)
	switch t {
	case "":
		return 0
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	if len(t) > 2 && t[0] == '0' {
		radix := 0
		switch t[1] {
		case 'x', 'X':
			radix = 16
		case 'o', 'O':
			radix = 8
		case 'b', 'B':
			radix = 2
		}
		if radix != 0 {
			n := 0.0
			for i := 2; i < len(t); i++ {
				d := digitValue(t[i])
				if d >= radix {
					return math.NaN()
				}
				n = n*float64(radix) + float64(d)
			}
			return n
		}
	}
	if !decimalLiteral(t) {
		return math.NaN()
	}
	return parseDecimal(t)
}

func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	}
	return 36
}

// parseDecimal reads a text already checked to be a decimal literal. Out of
// range values become infinities or zero, as in JavaScript.
func parseDecimal(t string) float64 {
	n, err := strconv.ParseFloat(t, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return n
}

// decimalLiteral reports a whole StrDecimalLiteral:
// [+-]? (digits [. digits?] | . digits) ([eE] [+-]? digits)?
func decimalLiteral(b string) bool {
	i := 0
	if i < len(b) && (b[i] == '+' || b[i] == '-') {
		i++
	}
	whole := digits(b, &i)
	fraction := 0
	if i < len(b) && b[i] == '.' {
		i++
		fraction = digits(b, &i)
	}
	if whole == 0 && fraction == 0 {
		return false
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if digits(b, &i) == 0 {
			return false
		}
	}
	return i == len(b)
}

func digits(b string, i *int) int {
	start := *i
	for *i < len(b) && b[*i] >= '0' && b[*i] <= '9' {
		*i++
	}
	return *i - start
}

// parseFloat is the global parseFloat: the longest decimal prefix after
// leading whitespace, else NaN.
func parseFloat(s string) float64 {
	t := strings.TrimLeftFunc(s, isJSSpace)
	switch {
	case strings.HasPrefix(t, "Infinity"), strings.HasPrefix(t, "+Infinity"):
		return math.Inf(1)
	case strings.HasPrefix(t, "-Infinity"):
		return math.Inf(-1)
	}
	i := 0
	if i < len(t) && (t[i] == '+' || t[i] == '-') {
		i++
	}
	whole := digits(t, &i)
	end := i
	fraction := 0
	if i < len(t) && t[i] == '.' {
		j := i + 1
		fraction = digits(t, &j)
		if whole > 0 || fraction > 0 {
			end, i = j, j
		}
	}
	if whole == 0 && fraction == 0 {
		return math.NaN()
	}
	if i < len(t) && (t[i] == 'e' || t[i] == 'E') {
		j := i + 1
		if j < len(t) && (t[j] == '+' || t[j] == '-') {
			j++
		}
		if digits(t, &j) > 0 {
			end = j
		}
	}
	return parseDecimal(strings.TrimRight(t[:end], "."))
}

// numberToString is Number::toString(10): the shortest digits that read
// back the same, laid out as JavaScript lays them out.
func numberToString(x float64) string {
	switch {
	case math.IsNaN(x):
		return "NaN"
	case x == 0:
		return "0"
	case math.IsInf(x, 1):
		return "Infinity"
	case math.IsInf(x, -1):
		return "-Infinity"
	}
	sign := ""
	if x < 0 {
		sign, x = "-", -x
	}
	// 'e' with precision -1 writes the shortest round-trip digits: "1.2345e+03".
	sci := strconv.FormatFloat(x, 'e', -1, 64)
	mantissa, exp, _ := strings.Cut(sci, "e")
	exponent, _ := strconv.Atoi(exp)
	ds := strings.Replace(mantissa, ".", "", 1)
	k, n := len(ds), exponent+1
	var body string
	switch {
	case k <= n && n <= 21:
		body = ds + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		body = ds[:n] + "." + ds[n:]
	case -6 < n && n <= 0:
		body = "0." + strings.Repeat("0", -n) + ds
	default:
		e, esign := n-1, "+"
		if e < 0 {
			e, esign = -e, "-"
		}
		if k == 1 {
			body = ds + "e" + esign + strconv.Itoa(e)
		} else {
			body = ds[:1] + "." + ds[1:] + "e" + esign + strconv.Itoa(e)
		}
	}
	return sign + body
}

// toNumber is the spec's toNumber (§3.1): a number is itself, a string
// parses or is 0 (NaN never appears), true is 1 and everything else is 0.
func toNumber(v Value) float64 {
	switch v := v.(type) {
	case Number:
		return float64(v)
	case String:
		if n := stringToNumber(string(v)); !math.IsNaN(n) {
			return n
		}
	case Bool:
		if v {
			return 1
		}
	}
	return 0
}

// maxString bounds the text evaluation builds, in bytes. JavaScript engines
// bound a string's length too (V8 near 2^29 UTF-16 units) and throw past
// it; this bound is far lower, so that a few lines doubling a string, or a
// list joined as text that holds the same big list many times over, cannot
// take gigabytes. Past it, evaluation reports a too-large problem.
const maxString = 1 << 20

// toString is String(v): null is "null" and a list joins its elements with
// commas, writing null elements as "". A list's text is cut off once longer
// than maxString bytes, so it is longer than maxString exactly when it was
// cut off.
func toString(v Value) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case Bool:
		return strconv.FormatBool(bool(v))
	case Number:
		return numberToString(float64(v))
	case String:
		return string(v)
	case List:
		return string(appendText(nil, v, maxString))
	}
	return "[object Object]"
}

// appendText appends String(v) to b, stopping once b is longer than limit
// bytes.
func appendText(b []byte, v Value, limit int) []byte {
	if len(b) > limit {
		return b
	}
	items, ok := v.(List)
	if !ok {
		s := toString(v)
		return append(b, s[:min(len(s), limit+1-len(b))]...)
	}
	for i, item := range items {
		if i > 0 {
			b = append(b, ',')
		}
		if item != nil {
			b = appendText(b, item, limit)
		}
		if len(b) > limit {
			break
		}
	}
	return b
}

// objectEqual is obj == p for an object and a number or a string: String(obj)
// compared with p. It writes only as much of the text as could match: one
// byte more than a string p, and for a number p none of a list's text,
// since only a list holding at most one element at every level reads as a
// number: any other's text holds a comma.
func objectEqual(obj, p Value) bool {
	if s, ok := p.(String); ok {
		return string(appendText(nil, obj, len(s))) == string(s)
	}
	for {
		items, ok := obj.(List)
		if !ok {
			break
		}
		switch len(items) {
		case 0:
			// "" reads as 0.
			return looseEqual(String(""), p)
		case 1:
			obj = items[0]
			if obj == nil {
				return looseEqual(String(""), p)
			}
		default:
			return false
		}
	}
	return looseEqual(String(toString(obj)), p)
}

// truthy is ToBoolean.
func truthy(v Value) bool {
	switch v := v.(type) {
	case nil:
		return false
	case Bool:
		return bool(v)
	case Number:
		return v != 0 && !math.IsNaN(float64(v))
	case String:
		return v != ""
	}
	return true
}

// looseEqual is IsLooselyEqual (==). Two objects are equal only when they
// are the same object (see sameObject).
func looseEqual(a, b Value) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch x := a.(type) {
	case Number:
		switch y := b.(type) {
		case Number:
			return x == y
		case String:
			return float64(x) == stringToNumber(string(y))
		}
	case String:
		switch y := b.(type) {
		case String:
			return x == y
		case Number:
			return stringToNumber(string(x)) == float64(y)
		}
	case Bool:
		if y, ok := b.(Bool); ok {
			return x == y
		}
		return looseEqual(boolNumber(x), b)
	}
	if y, ok := b.(Bool); ok {
		return looseEqual(a, boolNumber(y))
	}
	// One side is an object: compare its string form with the primitive.
	switch a.(type) {
	case Number, String:
		return isObject(b) && objectEqual(b, a)
	}
	switch b.(type) {
	case Number, String:
		return isObject(a) && objectEqual(a, b)
	}
	return sameObject(a, b)
}

// sameValue is Object.is: NaN is itself, 0 and -0 differ, and objects are
// equal only to themselves.
func sameValue(a, b Value) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case Number:
		y, ok := b.(Number)
		if !ok {
			return false
		}
		f, g := float64(x), float64(y)
		if math.IsNaN(f) {
			return math.IsNaN(g)
		}
		return f == g && math.Signbit(f) == math.Signbit(g)
	case Bool, String, Binding:
		return a == b
	}
	return sameObject(a, b)
}

// sameObject is JavaScript's identity of two objects. As in lang-core, a
// stored value is handed out as it is: every read of a $name, of a query's
// result or defaults, of a mutation's result, of a form field, and of an
// item or key of any of them is the same object, so `$o == $o` and
// `$o.items == $o.items` hold. Evaluating a literal, a value
// statement or a built-in call makes a new object, so `a == a` for a value
// statement `a = {x: 1}` does not. Stored values are never modified in
// place, which is what makes sharing them safe.
//
// A List is the same object as another when they share their backing
// array and length. An empty list has no backing array of its own, so it
// is never the same object as any list: `$l = []` then `$l == $l` is false
// here and true in lang-core.
func sameObject(a, b Value) bool {
	switch x := a.(type) {
	case List:
		y, ok := b.(List)
		return ok && len(x) > 0 && len(x) == len(y) && &x[0] == &y[0]
	case *Map:
		y, ok := b.(*Map)
		return ok && x == y
	case *Element:
		y, ok := b.(*Element)
		return ok && x == y
	case *Plan:
		y, ok := b.(*Plan)
		return ok && x == y
	}
	return false
}

func boolNumber(b Bool) Number {
	if b {
		return 1
	}
	return 0
}

// jsRound is Math.round: halves round toward +Inf.
func jsRound(x float64) float64 {
	if math.IsInf(x, 0) || math.IsNaN(x) || x == 0 {
		return x
	}
	floor := math.Floor(x)
	if x-floor >= 0.5 {
		floor++
	}
	// Math.round(-0.4) is -0.
	return math.Copysign(floor, x)
}

// utf16Len is a string's .length: its UTF-16 code units.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// utf16At is s[i] on a string: the UTF-16 unit at i as text. A lone
// surrogate reads as U+FFFD.
func utf16At(s string, i int) (string, bool) {
	if i < 0 {
		return "", false
	}
	for _, r := range s {
		if i >= utf16.RuneLen(r) {
			i -= utf16.RuneLen(r)
			continue
		}
		if utf16.RuneLen(r) == 1 {
			return string(r), true
		}
		return "\ufffd", true
	}
	return "", false
}
