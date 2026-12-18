package openuilang

import "testing"

// Expressions keep exactly the parentheses their precedence needs.
func TestSerializeExpression(t *testing.T) {
	tests := []struct{ src, want string }{
		{`(1 + 2) * 3`, `(1 + 2) * 3`},
		{`1 - (2 - 3)`, `1 - (2 - 3)`},
		{`(1 - 2) - 3`, `1 - 2 - 3`},
		{`-(a + b)`, `-(a + b)`},
		{`!a.b`, `!a.b`},
		{`(a || b) && c`, `(a || b) && c`},
		{`a ? b : c ? d : e`, `a ? b : (c ? d : e)`},
		{`(a ? b : c).d`, `(a ? b : c).d`},
		{`x[i + 1].y`, `x[i + 1].y`},
		{`{a: 1, "b c": [true, null], $d: "q\""}`, `{a: 1, "b c": [true, null], d: "q\""}`},
		{`@Count(xs) + Action([@Run(q)])`, `@Count(xs) + Action([@Run(q)])`},
		{`$v = $w + 1`, `$v = $w + 1`},
	}
	for _, tt := range tests {
		s := serializer{lib: builtinLibrary()}
		if got := string(s.node(nil, parseExpression(tokenize(tt.src)))); got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.src, got, tt.want)
		}
	}
}

// A tree serializes to a program that parses back to the same tree: named
// elements as statements, plans as action calls, bindings as $names, and
// non-null state after it (spec §9.2).
func TestSerializeProgram(t *testing.T) {
	lib := loadFixtureLibrary(t)
	src := `$q = "x"
$on = true
root = Stack([search, Card("c", [go, Text("t", null)]), share], "row")
search = Input("s", "Find", $q)
go = Button("Go", Action([@Set($q, $q + "!"), @Reset($on), @ToAssistant("m", {a: [1]}), @OpenUrl("u")]))
share = Button("Share", null, null, @CopyToClipboard("link"))`
	want := `root = Stack([search, Card("c", [go, Text("t")]), share], "row")
search = Input("s", "Find", $q)
go = Button("Go", Action([@Set($q, $q + "!"), @Reset($on), @ToAssistant("m", {a: [1]}), @OpenUrl("u")]))
share = Button("Share", null, null, @CopyToClipboard("link"))
$q = "x"
$on = true`
	p := Parse(src, lib)
	h := newFixtureHost(p, lib)
	e := newEvaluator(lib, h, h.budget)
	tree := e.evaluateRoot(p)
	got := serializeProgram(tree, p.State, lib)
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	before, _ := fixtureSummary(p, lib)
	after, _ := fixtureSummary(Parse(got, lib), lib)
	if !sameJSON(before, after) {
		t.Errorf("reparsed differs:\n%s\n%s", jsonText(t, before), jsonText(t, after))
	}
}
