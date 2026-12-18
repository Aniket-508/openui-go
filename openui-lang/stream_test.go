package openuilang

import (
	"fmt"
	"iter"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func textOf(t *testing.T, p *Program) string {
	t.Helper()
	children, _ := p.Root.Prop("children").(List)
	if len(children) == 0 {
		t.Fatalf("no children: %s", MarshalJSON(p.Root))
	}
	s, _ := children[0].(*Element).Prop("text").(String)
	return string(s)
}

// A $name ending the text may still grow, so it declares no state until
// more text or the end of the stream arrives (spec §4).
func TestStreamTrailingStateName(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push(`root = Stack([Text("a" + $d`)
	if _, ok := p.State.Get("$d"); ok {
		t.Errorf("state %s declares a growing name", MarshalJSON(p.State))
	}
	p = s.Push("ish")
	if _, ok := p.State.Get("$dish"); ok {
		t.Errorf("state %s declares a growing name", MarshalJSON(p.State))
	}
	p = s.End()
	if got := string(MarshalJSON(p.State)); got != `{"$dish":null}` {
		t.Errorf("state at end = %s", got)
	}
}

// While streaming, a statement still being written never replaces a
// completed one of the same name.
func TestStreamIncompleteRedefinition(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push("root = Stack([a])\na = Text(\"old\")\na = Text(\"ne")
	if got := textOf(t, p); got != "old" {
		t.Errorf("text = %q, want old", got)
	}
	if got := textOf(t, s.Push("w\")\n")); got != "new" {
		t.Errorf("text = %q, want new", got)
	}
}

func TestStreamReset(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	s.Push("root = Stack([Text(\"a\")])\n")
	s.Reset()
	if s.Text() != "" {
		t.Fatalf("text after reset = %q", s.Text())
	}
	p := s.Push("root = Stack([Text(\"b\")])")
	if got := textOf(t, p); got != "b" || s.Text() != "root = Stack([Text(\"b\")])" {
		t.Errorf("text = %q, stream text %q", got, s.Text())
	}
}

// Every chunk renders: a partial element is marked so, and the prose
// before a late fence is dropped once the fence arrives.
func TestStreamChunks(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	p := s.Push("Here you go:\n```openui\nroot = Stack([Text(\"hel")
	if p.Root == nil || !p.Root.Partial || !p.Incomplete || textOf(t, p) != "hel" {
		t.Fatalf("partial program: %s incomplete=%v", MarshalJSON(p.Root), p.Incomplete)
	}
	p = s.Push("lo\")])\n```\nDone.")
	if p.Root == nil || p.Root.Partial || p.Incomplete || textOf(t, p) != "hello" {
		t.Errorf("final program: %s incomplete=%v", MarshalJSON(p.Root), p.Incomplete)
	}
}

// diffPrograms describes how a differs from b, or returns "" when they are
// the same program.
func diffPrograms(a, b *Program) string {
	var out []string
	check := func(what string, same bool, x, y any) {
		if !same {
			out = append(out, fmt.Sprintf("%s: %v != %v", what, x, y))
		}
	}
	check("statements", slices.Equal(a.StatementNames(), b.StatementNames()), a.StatementNames(), b.StatementNames())
	check("root", same(a.Root, b.Root), string(MarshalJSON(a.Root)), string(MarshalJSON(b.Root)))
	check("root expression", sameNode(a.rootExpr, b.rootExpr), a.rootExpr, b.rootExpr)
	check("state", same(a.State, b.State), string(MarshalJSON(a.State)), string(MarshalJSON(b.State)))
	check("incomplete", a.Incomplete == b.Incomplete, a.Incomplete, b.Incomplete)
	check("unresolved", slices.Equal(a.Unresolved, b.Unresolved), a.Unresolved, b.Unresolved)
	check("orphans", slices.Equal(a.Orphans, b.Orphans), a.Orphans, b.Orphans)
	check("errors", reflect.DeepEqual(a.Errors, b.Errors), a.Errors, b.Errors)
	check("queries", slices.Equal(a.Queries(), b.Queries()), a.Queries(), b.Queries())
	check("mutations", slices.Equal(a.Mutations(), b.Mutations()), a.Mutations(), b.Mutations())
	return strings.Join(out, "\n")
}

// same is Equal with NaN the same as itself and object keys in order.
func same(a, b Value) bool {
	switch a := a.(type) {
	case Number:
		b, ok := b.(Number)
		return ok && (a == b || math.IsNaN(float64(a)) && math.IsNaN(float64(b)))
	case List:
		b, ok := b.(List)
		return ok && slices.EqualFunc(a, b, same)
	case *Map:
		b, ok := b.(*Map)
		if !ok || a.Len() != b.Len() {
			return false
		}
		next, stop := iter.Pull2(b.All())
		defer stop()
		for k, v := range a.All() {
			bk, bv, _ := next()
			if k != bk || !same(v, bv) {
				return false
			}
		}
		return true
	case *Element:
		b, ok := b.(*Element)
		return ok && (a == b || a != nil && b != nil && a.Name == b.Name && a.Statement == b.Statement &&
			a.Partial == b.Partial && same(a.Props, b.Props))
	case exprValue:
		b, ok := b.(exprValue)
		return ok && sameNode(a.node, b.node)
	}
	return Equal(a, b)
}

// sameNode is nodesEqual with NaN the same as itself.
func sameNode(a, b node) bool {
	return nodesEqual(a, b) || fmt.Sprint(a) == fmt.Sprint(b)
}

// streamed pushes text in chunks of size bytes and ends the stream.
func streamed(lib *Library, text string, size int) *Program {
	s := NewStream(lib)
	for i := 0; i < len(text); i += size {
		s.Push(text[i:min(i+size, len(text))])
	}
	return s.End()
}

// streamCases are programs whose stream once ended unlike their batch parse.
var streamCases = []string{
	// The end completes a redefinition that needed closing (spec §4, rule 7).
	"root = Stack([a])\na = Text(\"x\")\na = Text(\"y\"",
	// The tokenizer skips the stray $, so ? goes on with A (spec §1.4).
	"A=\n$?",
	"A=\n$?\nB = 1",
	// What the whole text leaves open closes the last statement.
	"a = Stack((1)])\n2",
	"a0000= Stack((0000(\"000000\")])0\n000",
	"root = Stack([a])\na = Text((\"x\"])\nb = Text(\"y\")",
	// A / ending a chunk may start a comment hiding a line.
	"root = Stack([Text(x)])\nx = 1\n/" + "/ c\n? 2 : 3",
	// Completed statements reached from the pending one, and replaced.
	"root = Stack([a, b])\na = Text(\"1\" + $n)\nb = Card([a, a])\n$n = 2\na = Text(\"2\")\nb = Card([a])",
	"root = Stack([c])\nc = Card([d])\nd = c\ne = Text(\"x\")",
	"root = Stack([Text(\"\" + q.v), Button(\"go\", Action([@Run(m)]))])\nq = Query(\"t\", {x: $x}, {v: 1})\nm = Mutation(\"u\", {})\n$x = q.v",
	"Here:\n```openui\nroot = Stack([a])\na = Text(\"hi\") // c\n```\nDone.",
}

// Streaming equals parsing (spec §4): pushed in chunks of any size, every
// program ends as Parse gives it.
func TestStreamEndEqualsParse(t *testing.T) {
	lib := loadFixtureLibrary(t)
	texts := slices.Clone(streamCases)
	for _, text := range fixtureTexts(t) {
		texts = append(texts, text)
	}
	for _, text := range texts {
		want := Parse(text, lib)
		for _, size := range []int{1, 2, 3, 7, 20, len(text) + 1} {
			if d := diffPrograms(streamed(lib, text, size), want); d != "" {
				t.Errorf("%q in chunks of %d:\n%s", text, size, d)
				break
			}
		}
	}
}

func FuzzStreamEndEqualsParse(f *testing.F) {
	for _, s := range streamCases {
		f.Add(s, uint8(1))
		f.Add(s, uint8(6))
	}
	for _, s := range syntaxSeeds {
		f.Add(s, uint8(3))
	}
	lib := loadFixtureLibrary(f)
	f.Fuzz(func(t *testing.T, text string, size uint8) {
		if len(text) > 4<<10 {
			t.Skip("input too long")
		}
		if d := diffPrograms(streamed(lib, text, int(size%32)+1), Parse(text, lib)); d != "" {
			t.Fatalf("in chunks of %d:\n%s", size%32+1, d)
		}
	})
}

// The end renders a pending redefinition that needed closing (spec §4,
// rule 7).
func TestStreamEndCompletesRedefinition(t *testing.T) {
	lib := loadFixtureLibrary(t)
	if got := textOf(t, streamed(lib, "root = Stack([a])\na = Text(\"x\")\na = Text(\"y\"", 5)); got != "y" {
		t.Errorf("text = %q, want y", got)
	}
}

// Chunks after the end are a new stream (spec §4, rule 7).
func TestStreamPushAfterEnd(t *testing.T) {
	s := NewStream(loadFixtureLibrary(t))
	s.Push("root = Stack([])\n")
	s.End()
	p := s.Push("x = 1\n")
	if got := p.StatementNames(); !slices.Equal(got, []string{"x"}) || s.Text() != "x = 1\n" {
		t.Errorf("statements %v, text %q after the end", got, s.Text())
	}
}

// A push costs what its own text does, not what the completed statements
// before it do: they are parsed and materialized once.
func TestStreamPushCost(t *testing.T) {
	lib := loadFixtureLibrary(t)
	// bytes returns what a push allocates once n statements are complete.
	bytes := func(n int) uint64 {
		s := NewStream(lib)
		for i := range n {
			s.Push(fmt.Sprintf("t%d = Text(\"item %d\")\n", i, i))
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := n; i < n+50; i++ {
			s.Push(fmt.Sprintf("t%d = Text(\"it", i))
			s.Push(fmt.Sprintf("em %d\")\n", i))
		}
		runtime.ReadMemStats(&after)
		return (after.TotalAlloc - before.TotalAlloc) / 100
	}
	// Copying the completed statements on every push made it 17 times as
	// much after 3000 statements as after 100.
	if few, many := bytes(100), bytes(3000); many > 4*few {
		t.Errorf("a push allocates %d bytes after 3000 statements, %d after 100", many, few)
	}
}

// BenchmarkStreamLong streams a root listing n statements, then the
// statements, in 20-byte chunks.
func BenchmarkStreamLong(b *testing.B) {
	lib := loadFixtureLibrary(b)
	for _, n := range []int{250, 500, 1000, 2000} {
		var text strings.Builder
		text.WriteString("root = Stack([")
		for i := range n {
			fmt.Fprintf(&text, "t%d, ", i)
		}
		text.WriteString("])\n")
		for i := range n {
			fmt.Fprintf(&text, "t%d = Text(\"item %d \" + $count)\n", i, i)
		}
		text.WriteString("$count = 0\n")
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				streamed(lib, text.String(), 20)
			}
		})
	}
}
