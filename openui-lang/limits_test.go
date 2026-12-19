package openuilang

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// The evaluation limits hold for a whole call, however its work is split
// and whatever does it: many state defaults, built-ins on big lists, texts
// doubled, values holding the same list many times over. Each case once
// took seconds and gigabytes; the allocation bounds are generous.

// maxAlloc bounds what a call cut off by a limit may allocate.
const maxAlloc = 64 << 20

// allocated returns the bytes f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

func countTooLarge(problems []Problem) int {
	n := 0
	for i := range problems {
		if problems[i].Code == "too-large" {
			n++
		}
	}
	return n
}

// numbers writes a $name holding the list 0..n-1.
func numbers(name string, n int) string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprint(i)
	}
	return name + " = [" + strings.Join(items, ",") + "]\n"
}

// manyDefaults is 200 state defaults, each a million steps on its own.
func manyDefaults() string {
	var b strings.Builder
	b.WriteString("root = Stack([Text(\"x\")])\n")
	b.WriteString(numbers("$big", 1000))
	for k := range 200 {
		fmt.Fprintf(&b, "$a%d = @Count(@Each($big, x, @Each($big, y, 1)))\n", k)
	}
	return b.String()
}

func TestStateDefaultsShareOneBudget(t *testing.T) {
	lib := loadFixtureLibrary(t)
	src := manyDefaults()
	var p *Program
	if n := allocated(func() { p = Parse(src, lib) }); n > maxAlloc {
		t.Errorf("Parse allocated %d MB", n>>20)
	}
	if n := countTooLarge(p.Errors); n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, p.Errors)
	}
	if v, _ := p.State.Get("$a199"); v != nil {
		t.Errorf("$a199 = %s, want null: the budget ran out before it", MarshalJSON(v))
	}

	_, problems := Check(src, lib, Policy{})
	if n := countTooLarge(problems); n != 1 {
		t.Errorf("Check reported too-large %d times, want once: %+v", n, problems)
	}
}

func TestBuiltinsChargeTheirLists(t *testing.T) {
	lib := loadFixtureLibrary(t)
	src := `root = Stack([Text("" + @Count(@Each($big, x, @Sum(@Sort($big)))))])` + "\n" + numbers("$big", 8000)
	rt := NewRuntime(lib)
	rt.SetProgram(Parse(src, lib), false)
	var problems []Problem
	if n := allocated(func() { _, problems = rt.Tree() }); n > maxAlloc {
		t.Errorf("Tree allocated %d MB", n>>20)
	}
	if n := countTooLarge(problems); n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, problems)
	}
}

func TestFilterCostDoesNotOverflow(t *testing.T) {
	// Each arg fits, but the comparisons alone cost 2^32 steps.
	items := make(List, 1<<16)
	p := mount(t, `root = Stack([Text("" + @Count(@Filter($items, "x", "==", $value)))])`)
	p.rt.SetState("$items", items)
	p.rt.SetState("$value", items[:len(items)-1])
	_, problems := p.rt.Tree()
	if n := countTooLarge(problems); n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, problems)
	}
}

// Each query reads the preceding one's cached plan twice. Count each copy,
// including the data the step carries, even when the data itself is shared.
func TestCachedActionPlansAreBounded(t *testing.T) {
	tests := []struct {
		name, first string
		doublings   int
	}{
		{"steps", `@Set($ran, true)`, 20},
		{"context", `@ToAssistant("send", $data)`, 10},
		{"params", `@CopyToClipboard($text)`, 10},
		{"substitution", `@Each([$data], x, @Set($saved, x))[0]`, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			fmt.Fprintf(&b, `root = Stack([Button("Run", Action([@Set($ran, true), q%d]))])
$ran = false
q0 = Query("t", {}, %s)
`, tt.doublings, tt.first)
			for i := 1; i <= tt.doublings; i++ {
				fmt.Fprintf(&b, "q%d = Query(\"t\", {}, Action([q%d, q%d]))\n", i, i-1, i-1)
			}
			p := mount(t, b.String())
			p.rt.SetState("$data", make(List, 1024))
			p.rt.SetState("$text", String(strings.Repeat("x", 64<<10)))
			// A failed default must not be cached as an empty plan:
			// otherwise the second draw could run the prefix.
			for range 2 {
				checkActionTooLarge(t, p.rt)
			}
		})
	}
}

// The nested lists copy the same steps again and again, without reading
// any stored plans. Flattening alone must spend from the budget.
func TestActionListChargesCopies(t *testing.T) {
	src := `root = Stack([Button("Run", ` + strings.Repeat(`Action([@Set($ran, true), `, 24) +
		`Action(@Each($items, x, @Set($ran, true)))` + strings.Repeat("])", 24) + `)])` + "\n$ran = false"
	p := mount(t, src)
	p.rt.SetState("$items", make(List, 40000))
	checkActionTooLarge(t, p.rt)
}

func checkActionTooLarge(t *testing.T, rt *Runtime) {
	t.Helper()
	var root *Element
	var problems []Problem
	if n := allocated(func() { root, problems = rt.Tree() }); n > maxAlloc {
		t.Errorf("Tree allocated %d MB", n>>20)
	}
	if n := countTooLarge(problems); n != 1 {
		t.Fatalf("too-large reported %d times, want once: %+v", n, problems)
	}
	button := root.Prop("children").(List)[0].(*Element)
	plan, _ := button.Prop("action").(*Plan)
	if plan == nil || plan.Len() != 0 {
		t.Fatalf("action = %T with %d steps, want an empty plan", button.Prop("action"), plan.Len())
	}
	if fx := rt.Act("Run", "", plan); len(fx) != 0 || rt.Field("", "$ran") != Bool(false) {
		t.Error("a cut-off action ran")
	}
}

func TestJoinedTextIsBounded(t *testing.T) {
	lib := loadFixtureLibrary(t)
	var b strings.Builder
	b.WriteString("root = Stack([Text(s16)])\ns0 = \"" + strings.Repeat("x", 10000) + "\"\n")
	for k := 1; k <= 16; k++ {
		fmt.Fprintf(&b, "s%d = s%d + s%d\n", k, k-1, k-1)
	}
	rt := NewRuntime(lib)
	rt.SetProgram(Parse(b.String(), lib), false)
	var problems []Problem
	if n := allocated(func() { _, problems = rt.Tree() }); n > maxAlloc {
		t.Errorf("Tree allocated %d MB", n>>20)
	}
	if n := countTooLarge(problems); n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, problems)
	}
}

func TestJoinUnderTheCap(t *testing.T) {
	half := strings.Repeat("x", maxString/2)
	if got := evalExpr(t, `"`+half+`" + "`+half+`"`); got != String(half+half) {
		t.Errorf("a join of exactly maxString bytes failed: got %d bytes", len(toString(got)))
	}
	if got := evalExpr(t, `"`+half+`" + "`+half+`" + "x"`); got != nil {
		t.Errorf("a join past maxString = %d bytes, want null", len(toString(got)))
	}
}

// A $name doubled by every click holds the same list ever more times over;
// each click's walk of it is charged, so the doubling stops at the budget
// and the runtime reports it.
func TestSharedValuesAreCharged(t *testing.T) {
	p := mount(t, `root = Stack([b])
b = Button("Double", @Set($a, [$a, $a]))
$a = [1, 2, 3, 4]`)
	for range 40 {
		p.click("b", "")
	}
	a, _ := p.rt.store.values.Get("$a")
	if w := weigh(a, 4*maxSteps); w > 2*maxSteps {
		t.Errorf("$a weighs %d, past twice the budget", w)
	}
	if n := countTooLarge(p.rt.Problems()); n != 1 {
		t.Errorf("too-large reported %d times, want once: %+v", n, p.rt.Problems())
	}
}

func TestListTextIsCutOff(t *testing.T) {
	// 2^30 copies of a 10-byte text, held as 30 shared levels.
	v := Value(String(strings.Repeat("y", 10)))
	for range 30 {
		v = List{v, v}
	}
	if n := len(toString(v)); n != maxString+1 {
		t.Errorf("text of %d bytes, want it cut off at maxString+1", n)
	}
	if looseEqual(v, String("y")) {
		t.Error(`v == "y"`)
	}
}
