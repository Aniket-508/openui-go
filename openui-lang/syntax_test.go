package openuilang

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// sexpr writes an expression tree as an s-expression: strings quoted,
// numbers bare, references by name, calls as (Name args…) or (@name args…)
// for a library function, and operators as (op operands…).
func sexpr(n node) string {
	switch n := n.(type) {
	case strNode:
		return strconv.Quote(n.v)
	case numNode:
		return numberToString(n.v)
	case boolNode:
		return strconv.FormatBool(n.v)
	case nullNode:
		return "null"
	case refNode:
		return n.name
	case stateNode:
		return n.name
	case tooDeepNode:
		return "TOO-DEEP"
	case listNode:
		return "[" + sexprs(n.items) + "]"
	case mapNode:
		parts := make([]string, len(n.entries))
		for i, e := range n.entries {
			parts[i] = strconv.Quote(e.name) + ": " + sexpr(e.value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case callNode:
		name := n.name
		if n.fn {
			name = "@" + name
		}
		return "(" + strings.TrimSpace(name+" "+sexprs(n.args)) + ")"
	case assignNode:
		return "(= " + n.name + " " + sexpr(n.x) + ")"
	case notNode:
		return "(! " + sexpr(n.x) + ")"
	case negNode:
		return "(neg " + sexpr(n.x) + ")"
	case binNode:
		return "(" + n.op.String() + " " + sexpr(n.left) + " " + sexpr(n.right) + ")"
	case condNode:
		return "(? " + sexprs([]node{n.cond, n.then, n.els}) + ")"
	case memberNode:
		return "(. " + sexpr(n.x) + " " + strconv.Quote(n.field) + ")"
	case indexNode:
		return "(idx " + sexpr(n.x) + " " + sexpr(n.index) + ")"
	default:
		// Forms the parser never makes.
		return fmt.Sprintf("<%T>", n)
	}
}

func sexprs(ns []node) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = sexpr(n)
	}
	return strings.Join(parts, " ")
}

// height is the height of an expression tree, a leaf being 1.
func height(n node) int {
	h := 0
	switch n := n.(type) {
	case listNode:
		h = maxHeight(n.items...)
	case mapNode:
		for _, e := range n.entries {
			h = max(h, height(e.value))
		}
	case callNode:
		h = maxHeight(n.args...)
	case assignNode:
		h = height(n.x)
	case notNode:
		h = height(n.x)
	case negNode:
		h = height(n.x)
	case binNode:
		h = maxHeight(n.left, n.right)
	case condNode:
		h = maxHeight(n.cond, n.then, n.els)
	case memberNode:
		h = height(n.x)
	case indexNode:
		h = maxHeight(n.x, n.index)
	default:
		// A leaf.
	}
	return h + 1
}

func maxHeight(ns ...node) int {
	h := 0
	for _, n := range ns {
		h = max(h, height(n))
	}
	return h
}

func hasTooDeep(n node) bool {
	found := false
	walk(n, func(n node) {
		_, deep := n.(tooDeepNode)
		found = found || deep
	})
	return found
}

func TestSplitStatements(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"one per line", "root = Stack([a])\na = 1", []string{"root@0-17: Stack ( [ a ] )", "a@18-23: #1"}},
		{
			"lines without the shape are skipped",
			"hello world\n\nx = 1\n= 2\n1 = 3\ny\nz == 4\n$s = 5\nCard = 6",
			[]string{"x@13-18: #1", "$s@38-44: #5", "Card@45-53: #6"},
		},
		{"empty expression is skipped", "x =\ny = 1", []string{"y@4-9: #1"}},
		{"brackets span lines", "x = [1,\n 2]\ny = 3", []string{"x@0-11: [ #1 , #2 ]", "y@12-17: #3"}},
		{"unclosed bracket takes the rest", "x = [1\ny = 2", []string{"x@0-12: [ #1 y = #2"}},
		{"extra closer does not go negative", "x = 1)\ny = 2", []string{"x@0-6: #1 )", "y@7-12: #2"}},
		{"string spans lines", "x = \"a\nb\"\ny = 1", []string{`x@0-9: "a\nb"`, "y@10-15: #1"}},
		{
			"spec ternary example",
			"status = $count > 0\n  ? \"Has items\"\n  : \"Empty\"\nx = 1",
			[]string{`status@0-47: $count > #0 ? "Has items" : "Empty"`, "x@48-53: #1"},
		},
		{"? after blank lines", "x = c\n\n\n? a : b\ny = 1", []string{"x@0-15: c ? a : b", "y@16-21: #1"}},
		{"? ending a line", "x = c ?\n a\n : b\ny = 2", []string{"x@0-15: c ? a : b", "y@16-21: #2"}},
		{"? right after =", "x =\n? 1 : 2", []string{"x@0-11: ? #1 : #2"}},
		{"nested ternary lines", "x = a\n? b\n: c\n? d\n: e", []string{"x@0-21: a ? b : c ? d : e"}},
		// Spec §1.4 rule 3 would continue this statement; lang-core ends it.
		{"empty else-branch ends the statement", "x = c ? a :\n  b\ny = 1", []string{"x@0-11: c ? a :", "y@16-21: #1"}},
		{"object colon does not close a ternary", "x = c ? {a: 1}\n: 2", []string{"x@0-18: c ? { a : #1 } : #2"}},
		{"colon without ? ends at the line", "x = a\n: b", []string{"x@0-5: a"}},
		{"state name keeps its $", "$s = $t", []string{"$s@0-7: $t"}},
		{"crlf", "a = 1\r\nb = 2\r\n", []string{"a@0-6: #1", "b@7-13: #2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, s := range splitStatements(tokenize(tt.src)) {
				if s.state != strings.HasPrefix(s.id, "$") {
					t.Errorf("statement %s: state = %v", s.id, s.state)
				}
				got = append(got, fmt.Sprintf("%s@%d-%d: %s", s.id, s.start, s.end, describeTokens(s.tokens)))
			}
			if strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("splitStatements(%q)\n got %q\nwant %q", tt.src, got, tt.want)
			}
		})
	}
}

func TestParseExpression(t *testing.T) {
	tests := []struct {
		name, src, want string
	}{
		// Spec §1.5 precedence; the expressions of fixture 008.
		{"mul before add", "1 + 2 * 3 - 4 / 2", "(- (+ 1 (* 2 3)) (/ 4 2))"},
		{"negative literals", "-2 * -3", "(* -2 -3)"},
		{"remainder", "7 % 4", "(% 7 4)"},
		{"left associative", "10 - 2 - 3", "(- (- 10 2) 3)"},
		{"comparison before equality", "2 > 1 == true", "(== (> 2 1) true)"},
		{"unary stacks", `!!"x" && "ok"`, `(&& (! (! "x")) "ok")`},
		{"and before or", "1 || 2 && 0", "(|| 1 (&& 2 0))"},
		{"parentheses", "(1 + 2) * 3", "(* (+ 1 2) 3)"},
		{"comparisons", "a >= b != c <= d", "(!= (>= a b) (<= c d))"},
		{"unary before binary", "!a == b", "(== (! a) b)"},
		{"unary minus on a name", "-a.b", "(neg (. a \"b\"))"},
		{"spaced minus", "- 2", "(neg 2)"},
		{"subtraction without spaces", "a-1", "(- a 1)"},
		{"ternary is right associative", "a ? b : c ? d : e", "(? a b (? c d e))"},
		{"ternary binds loosest", "a || b ? c + 1 : d", "(? (|| a b) (+ c 1) d)"},
		{"ternary missing else", "a ? b", "(? a b null)"},

		// Member access and indexing.
		{"chain", "a.b.c[0].d", `(. (idx (. (. a "b") "c") 0) "d")`},
		{"digits field", "m.0", `(. m "0")`},
		{"decimal field", "m.0.1", `(. m "0.1")`},
		{"index chain", "m[1][0]", "(idx (idx m 1) 0)"},
		{"field tokens", `a."k".Foo.$b.-1`, `(. (. (. (. a "k") "Foo") "b") "-1")`},
		{"keyword field", "a.true", `(. a "?")`},
		{"dangling dot", "a.", `(. a "?")`},
		{"member is not callable", "foo.bar(x)", `(. foo "bar")`},
		{"index any primary", `"ab"[0]`, `(idx "ab" 0)`},

		// Calls (spec §1.5).
		{"component", `Stack([a], "row")`, `(Stack [a] "row")`},
		{"optional commas", "Foo(1 2, 3,)", "(Foo 1 2 3)"},
		{"built-in needs @", "Count(a)", "Count"},
		{"built-in", "@Count(a)", "(Count a)"},
		{"library function", "@double(1)", "(@double 1)"},
		{"Action without @", "Action([@Run(q)])", "(Action [(Run q)])"},
		{"Action with @", "@Action([])", "(Action [])"},
		{"reserved forms are calls", `Query("t", {}, [])`, `(Query "t" {} [])`},
		{"@ name without call", "@Each", "Each"},
		{"uppercase reference", "Card", "Card"},

		// Operands.
		{"literals", `["s", 1.5, true, false, null]`, `["s" 1.5 true false null]`},
		{
			"object keys",
			`{name: "x", "quoted key": 1, 2: "two", $s: 3, Card: 4, 1.50: 5, -1: 6,}`,
			`{"name": "x", "quoted key": 1, "2": "two", "s": 3, "Card": 4, "1.5": 5, "-1": 6}`,
		},
		{"other key token", "{[: 1}", `{"?": 1}`},
		{"missing colon", "{a 1}", `{"a": 1}`},
		{"state", "$s", "$s"},
		{"assignment", "$s = 1 + 2", "(= $s (+ 1 2))"},
		{"state comparison", "$s == 1", "(== $s 1)"},
		{"unexpected token", ") 1", "null"},
		{"empty", "", "null"},
		{"double comma reads null", "[1,,2]", "[1 null 2]"},

		// Missing closers are assumed.
		{"open list", "[1, 2", "[1 2]"},
		{"open call", "Foo(a", "(Foo a)"},
		{"open group", "(1 + 2", "(+ 1 2)"},
		{"open index", "a[1", "(idx a 1)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sexpr(parseExpression(tokenize(tt.src))); got != tt.want {
				t.Errorf("parseExpression(%q)\n got %s\nwant %s", tt.src, got, tt.want)
			}
		})
	}
}

func TestParseExpressionDepth(t *testing.T) {
	tests := []struct {
		name, src string
		deep      bool
	}{
		// Recursion stops a level early, where a cut-off leaf still fits.
		{"63 nested lists", strings.Repeat("[", 63), false},
		{"64 nested lists", strings.Repeat("[", 64), true},
		{"62 unary operators", strings.Repeat("!", 62) + "a", false},
		{"63 unary operators", strings.Repeat("!", 63) + "a", true},
		{"63 members", "a" + strings.Repeat(".b", 63), false},
		{"64 members", "a" + strings.Repeat(".b", 64), true},
		{"63 additions", "a" + strings.Repeat("+a", 63), false},
		{"64 additions", "a" + strings.Repeat("+a", 64), true},
		{"62 members in a list", "[a" + strings.Repeat(".b", 62), false},
		{"63 members in a list", "[a" + strings.Repeat(".b", 63), true},
		{"right-nested ternaries", strings.Repeat("a ? b : ", 70) + "c", true},
		// Chains in nested brackets add up to one height.
		{"chains in nested lists", nestedChains(10, 10), true},
		{"short chains in nested lists", nestedChains(5, 10), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := parseExpression(tokenize(tt.src))
			if hasTooDeep(n) != tt.deep {
				t.Errorf("cut off = %v, want %v", !tt.deep, tt.deep)
			}
			if h := height(n); h > maxExprDepth {
				t.Errorf("height %d exceeds %d", h, maxExprDepth)
			}
		})
	}
}

// nestedChains returns n lists nested, each followed by a chain of k
// members: [[a].b.b].b.b with n = k = 2.
func nestedChains(n, k int) string {
	s := "a"
	for range n {
		s = "[" + s + "]" + strings.Repeat(".b", k)
	}
	return s
}

func TestParseExpressionTooDeepDropsTheRest(t *testing.T) {
	src := "Foo(" + strings.Repeat("[", 80) + "1" + strings.Repeat("]", 80) + ", 2)"
	got := sexpr(parseExpression(tokenize(src)))
	want := "(Foo " + strings.Repeat("[", 62) + "TOO-DEEP" + strings.Repeat("]", 62) + ")"
	if got != want {
		t.Errorf("parseExpression(%q)\n got %s\nwant %s", src, got, want)
	}
}
