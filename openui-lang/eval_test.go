package openuilang

import (
	"strconv"
	"strings"
	"testing"
)

// evalExpr evaluates a lone expression with no state and no results.
func evalExpr(t *testing.T, src string) Value {
	t.Helper()
	m := newMaterializer(&statements{}, nil, builtinLibrary(), false, newMemoCache())
	n := m.expr(parseExpression(tokenize(src)), nil)
	h := newFixtureHost(emptyProgram(false), builtinLibrary())
	return newEvaluator(h.lib, h, h.budget).eval(n, false)
}

func TestEvalJSSemantics(t *testing.T) {
	tests := []struct {
		src  string
		want Value
	}{
		{`1 / 0`, Number(0)},
		{`7 % 0`, Number(0)},
		{`-7 % 3`, Number(-1)},
		{`"a" + null`, String("a")},
		{`null + 1`, Number(1)},
		{`"n" + [1, null, 2]`, String("n1,,2")},
		{`"5" == 5`, Bool(true)},
		{`[1, 2] == "1,2"`, Bool(true)},
		{`[1, 2] == "1,"`, Bool(false)},
		{`"1,2,3" == [1, [2, 3]]`, Bool(true)},
		{`[[5]] == 5`, Bool(true)},
		{`[" 7 "] == 7`, Bool(true)},
		{`[] == 0`, Bool(true)},
		{`[null] == 0`, Bool(true)},
		{`[[]] == ""`, Bool(true)},
		{`[1, 2] == 1`, Bool(false)},
		{`{a: "x"}[["a"]]`, String("x")},
		{`null == false`, Bool(false)},
		{`true && "x"`, String("x")},
		{`0 || "y"`, String("y")},
		{`"" && 1`, String("")},
		{`-"3"`, Number(-3)},
		{`!""`, Bool(true)},
		{`"10" > "9"`, Bool(true)},
		{`[1, 2, 3].length`, Number(3)},
		{`[{a: 1}, {b: 2}, 3].a`, List{Number(1), nil, nil}},
		{`"héllo".length`, Number(5)},
		{`"abc"[1]`, String("b")},
		{`[1, 2][1.5]`, nil},
		{`[1, 2]["1"]`, Number(2)},
		{`[1, 2][[1]]`, Number(1)},
		{`"ab"[[1]]`, String("b")},
		{`[1, 2][-1]`, nil},
		{`{a: 1}["a"]`, Number(1)},
		{`{a: 1}.b`, nil},
		{`null.a`, nil},
		{`[[1, 2], [3]].0`, List{Number(1), Number(3)}},
		{`@Count([1, 2, 3])`, Number(3)},
		{`@Each([1, 2], i, i * 10)`, List{Number(10), Number(20)}},
		{`@Each([{v: 1}, {v: 2}], "r", r.v + 1)`, List{Number(2), Number(3)}},
		{`@Each(5, i, i)`, List{}},
		{`@Each([1], i)`, List{}},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			if got := evalExpr(t, tt.src); !Equal(got, tt.want) {
				t.Errorf("got %s, want %s", MarshalJSON(got), MarshalJSON(tt.want))
			}
		})
	}
}

// A runtime problem names the element and prop worked out from the tree:
// a component made by an expression reports on the prop holding it, as in
// lang-core.
func TestEvalRuntimeErrorSite(t *testing.T) {
	lib := loadFixtureLibrary(t)
	tests := []struct {
		src, component, statement, prop string
	}{
		{"$n = 5\nroot = Stack([t])\nt = Text(@Upper($n))", "Text", "t", "text"},
		{"$n = 5\n$on = true\nroot = Stack([$on ? Text(@Upper($n)) : null])", "Stack", "root", "children"},
		{"$n = 5\nroot = Stack(@Each([1], i, Text(@Upper($n))))", "Stack", "root", "children"},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			p := Parse(tt.src, lib)
			h := newFixtureHost(p, lib)
			e := newEvaluator(lib, h, h.budget)
			if e.evaluateRoot(p) == nil {
				t.Fatal("nothing rendered")
			}
			if len(e.problems) != 1 {
				t.Fatalf("problems = %+v, want one", e.problems)
			}
			pr := e.problems[0]
			if pr.Code != "runtime-error" || pr.Component != tt.component || pr.StatementID != tt.statement ||
				!strings.Contains(pr.Message, `prop "`+tt.prop+`"`) {
				t.Errorf("got %+v", pr)
			}
		})
	}
}

// Elements nested in an @Each template are copied once per item, not once
// per path through their named args, so nesting stays linear.
func TestEvalEachNestedTemplate(t *testing.T) {
	lib := loadFixtureLibrary(t)
	var b strings.Builder
	b.WriteString("root = Stack(@Each([1, 2, 3], x, c0))\n")
	for i := range 60 {
		b.WriteString("c" + strconv.Itoa(i) + ` = Card("t", [c` + strconv.Itoa(i+1) + "])\n")
	}
	b.WriteString(`c60 = Text("leaf")`)
	p := Parse(b.String(), lib)
	sum, _ := fixtureSummary(p, lib)
	children := sum["root"].(map[string]any)["props"].(map[string]any)["children"].([]any)
	if len(children) != 3 {
		t.Fatalf("got %d children", len(children))
	}
}

func TestEvalStepBudget(t *testing.T) {
	items := make([]string, 1100)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}
	list := "[" + strings.Join(items, ", ") + "]"
	src := "$l = " + list + "\nroot = Stack([Text(@Count(@Each($l, a, @Each($l, b, a))))])"
	lib := loadFixtureLibrary(t)
	p := Parse(src, lib)
	h := newFixtureHost(p, lib)
	e := newEvaluator(lib, h, h.budget)
	e.evaluateRoot(p)
	problems := h.budget.problems(e.problems)
	n := 0
	for _, pr := range problems {
		if pr.Code == "too-large" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, problems)
	}
}
