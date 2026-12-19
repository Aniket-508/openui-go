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

// Only a read of $d declares it before the final $d grows into $dish.
func TestStreamEarlierStateRead(t *testing.T) {
	lib := loadFixtureLibrary(t)
	for _, tt := range []struct {
		first string
		read  bool
	}{
		{`"$d"`, false},
		{`'say \'$d\''`, false},
		{`{$d: 1}`, false},
		{`x.$d`, false},
		{`$d = 1`, false},
		{`$day`, false},
		{`$d`, true},
		{`"$d" + $d`, true},
	} {
		s := NewStream(lib)
		p := s.Push(`root = Stack([Text(` + tt.first + `), Text($d`)
		if _, ok := p.State.Get("$d"); ok != tt.read {
			t.Errorf("after %s, state = %s, want $d declared: %v", tt.first, MarshalJSON(p.State), tt.read)
		}
		p = s.Push("ish)])")
		if _, ok := p.State.Get("$dish"); !ok {
			t.Errorf("after %s, state = %s, missing $dish", tt.first, MarshalJSON(p.State))
		}
	}
}

// A name in a comment or in prose after a fence is not the earlier read
// at the end of the prepared program.
func TestStreamIgnoredTrailingName(t *testing.T) {
	lib := loadFixtureLibrary(t)
	for _, text := range []string{
		"root = Stack([Text($d // $d",
		"```openui\nroot = Stack([Text($d\n```\nSee $d",
	} {
		p := NewStream(lib).Push(text)
		if _, ok := p.State.Get("$d"); !ok {
			t.Errorf("%q: state = %s, missing $d", text, MarshalJSON(p.State))
		}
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

// A late fence keeps the text of a settled statement but changes the
// following token from prose to a ternary continuation.
func TestStreamFenceChangesLookahead(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	s.Push("$price = true\nHere is the UI:\npreview\n")
	p := s.Push("```openui\n$price = true\n? 10 : 20\nroot = Stack([])\n```")
	want := Parse(s.Text(), lib)
	if d := diffPrograms(p, want); d != "" {
		t.Errorf("after the fence:\n%s", d)
	}
	if d := diffPrograms(s.End(), want); d != "" {
		t.Errorf("at end:\n%s", d)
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
	"$price = true\nHere is the UI:\npreview\n```openui\n$price = true\n? 10 : 20\nroot = Stack([])",
	"```openui\n$price = true\n```\npreview\n```openui\n? 10 : 20\nroot = Stack([])\n```",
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
	bytes := func(n int, prefix string) uint64 {
		s := NewStream(lib)
		if prefix != "" {
			s.Push(prefix)
		}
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
	for _, prefix := range []string{"", "```openui\n"} {
		if few, many := bytes(100, prefix), bytes(3000, prefix); many > 4*few {
			t.Errorf("prefix %q: a push allocates %d bytes after 3000 statements, %d after 100", prefix, many, few)
		}
	}
}

func streamPage(n int) string {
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
	return text.String()
}

// Keep every snapshot across appends, a changed last reference, out-of-order
// resolution and a redefinition. A later push must not modify an older tree,
// its unresolved suffix, or its growing orphan list.
func TestStreamSnapshotsStayImmutable(t *testing.T) {
	lib := loadFixtureLibrary(t)
	s := NewStream(lib)
	var snapshots []*Program
	var sources []string
	push := func(chunk string) {
		snapshots = append(snapshots, s.Push(chunk))
		sources = append(sources, s.Text())
	}
	push("root = Stack([")
	for i := range 36 {
		push(fmt.Sprintf("t%d, ", i))
	}
	push("T")
	push("itle])\n")
	for i := range 24 {
		push(fmt.Sprintf("t%d = Text(\"%d\")\n", i, i))
	}
	push("Title = Text(\"Last\")\n")
	push("orphan = Text(\"ignored\")\n")
	push("other = Text(\"unused\")\n")
	push("t30 = Text(\"inserted\")\n")
	push("t0 = Text(\"changed\")\n")
	push("root = Stack([other, orphan])\n")
	s.End()
	s.Reset()
	for i, got := range snapshots {
		if d := diffPrograms(got, Parse(sources[i], lib)); d != "" {
			t.Fatalf("snapshot %d changed:\n%s", i, d)
		}
	}
}

func TestStreamLongReferenceLists(t *testing.T) {
	lib := loadFixtureLibrary(t)
	for _, tail := range []string{"X", "X,", "X()", "x.y", "x + 1", "x y", "$a", "[x]", "x ? a : b"} {
		src := "root = Stack([" + strings.Repeat("item, ", 24) + tail + "])"
		s := NewStream(lib)
		s.Push(src[:len(src)-3])
		got := s.Push(src[len(src)-3:])
		if d := diffPrograms(got, Parse(src, lib)); d != "" {
			t.Errorf("list ending %q:\n%s", tail, d)
		}
	}
}

func TestStreamSnapshotAllocations(t *testing.T) {
	lib := loadFixtureLibrary(t)
	text := streamPage(500)
	// Rebuilding the two full lists and lexer storage on each push cost
	// over 30 MiB for this page. Leave room for allocator differences.
	for _, input := range []string{text, "```openui\n" + text + "```"} {
		var got *Program
		n := allocated(func() { got = streamed(lib, input, 20) })
		if n > 20<<20 {
			t.Errorf("streaming %d bytes allocated %d bytes", len(input), n)
		}
		if d := diffPrograms(got, Parse(input, lib)); d != "" {
			t.Fatal(d)
		}
	}
}

// BenchmarkStreamLong streams a root listing n statements, then the
// statements, in 20-byte chunks, with and without a markdown fence.
func BenchmarkStreamLong(b *testing.B) {
	lib := loadFixtureLibrary(b)
	for _, n := range []int{250, 500, 1000, 2000} {
		text := streamPage(n)
		for _, tc := range []struct{ name, input string }{
			{"plain", text},
			{"fenced", "```openui\n" + text + "```"},
		} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, n), func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(tc.input)))
				for b.Loop() {
					streamed(lib, tc.input, 20)
				}
			})
		}
	}
}
