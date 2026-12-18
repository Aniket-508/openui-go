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
