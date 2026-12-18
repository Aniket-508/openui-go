package difftest

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/Aniket-508/openui-go/difftest/fixture"
	"github.com/Aniket-508/openui-go/difftest/gen"
	"github.com/Aniket-508/openui-go/difftest/oracle"
	ol "github.com/Aniket-508/openui-go/openui-lang"
)

// The differential tests run openuilang and the official lang-core (the
// oracle) on the same input and diff their canonical Level-1 summaries with
// the fixture comparison rules, after reconciling the accepted divergences of
// divergences_test.go.

// env is the fixture library loaded on both sides, and the fixture cases.
type env struct {
	lib   *ol.Library
	names names
	o     *oracle.Oracle
	cases []fixture.Case
}

// loadEnv loads the env once per process. The fuzzing engine calls the fuzz
// function sequentially within a worker process, and no test here is
// parallel, so the one oracle is never used concurrently.
var loadEnv = sync.OnceValues(func() (*env, error) {
	data, err := os.ReadFile(filepath.Join(fixtures, "library.json"))
	if err != nil {
		return nil, err
	}
	lib, err := ol.ParseLibrary(data)
	if err != nil {
		return nil, err
	}
	o, err := oracle.New(data)
	if err != nil {
		return nil, err
	}
	cases, err := fixture.Load(fixtures)
	if err != nil {
		return nil, err
	}
	return &env{lib, libraryNames(lib), o, cases}, nil
})

func setup(t testing.TB) *env {
	t.Helper()
	e, err := loadEnv()
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// TestDifferentialFixtures runs every program fixture through both
// implementations: batch parse, the fixture's chunks streamed, and the edit.
func TestDifferentialFixtures(t *testing.T) {
	e := setup(t)
	for _, c := range e.cases {
		if c.Checks != nil {
			continue
		}
		t.Run(c.ID, func(t *testing.T) {
			switch {
			case c.Chunks != nil:
				e.batch(t, strings.Join(c.Chunks, ""))
				e.stream(t, c.Chunks)
			case c.HasPatch:
				e.batch(t, c.Input)
				e.edit(t, c.Input, c.Patch)
			default:
				e.batch(t, c.Input)
			}
		})
	}
}

// TestDifferentialRegressions runs programs on which the two once
// disagreed.
func TestDifferentialRegressions(t *testing.T) {
	e := setup(t)
	for _, text := range []string{
		// Every read of a $name is the same object.
		"$o = {x: 1}\nroot = Text($o == $o ? \"same\" : \"diff\")",
		"$o = {x: 1}\nroot = Text($o != $o ? \"ne\" : \"eq\")",
		"$o = {l: [1]}\nroot = Text($o.l == $o.l ? \"same\" : \"diff\")",
		"a = {x: 1}\nroot = Text(a == a ? \"same\" : \"diff\")",
		"c = Text(\"x\")\nroot = Text(c == c ? \"same\" : \"diff\")",
		"$o = [{x: 1}]\nroot = Stack(@Each($o, it, Text(it == it ? \"same\" : \"diff\")))",
		// A query's defaults read a query declared after it.
		"root = Stack([Text(a.x)])\na = Query(\"listTickets\", {}, {x: c.y})\nc = Query(\"nope\", {}, {y: \"Y\"})",
		// Plans are compared action by action.
		"$n = 1\nroot = Button(\"Go\", Action([@ToAssistant(\"hi\", {k: $n}), @OpenUrl(\"https://x.y\"), @Set($n, $n + 1), @Reset($n), @CopyToClipboard(\"c\")]))",
	} {
		t.Run(text, func(t *testing.T) { e.batch(t, text) })
	}
}

// maxInput bounds a fuzz input; longer ones only slow the oracle down.
const maxInput = 4 << 10

// FuzzDifferential compares batch parse, a random chunked stream and an edit
// merge of generated programs. base seeds the generator with a fixture
// program (or whatever the fuzzing engine makes of it), and seed drives the
// grammar, the chunk splits and the patch. Every eighth seed uses base as the
// program verbatim, so the engine's own mutations reach the parser.
func FuzzDifferential(f *testing.F) {
	e := setup(f)
	for i := range e.cases {
		c := &e.cases[i]
		text := c.Input
		if c.Chunks != nil {
			text = strings.Join(c.Chunks, "")
		}
		if text == "" {
			continue
		}
		for seed := range uint64(4) {
			f.Add(text, seed)
		}
	}
	f.Add("", uint64(1))
	f.Fuzz(func(t *testing.T, base string, seed uint64) {
		if len(base) > maxInput {
			t.Skip("input too long")
		}
		if !utf8.ValidString(base) {
			// Go keeps invalid bytes in a string where Goja's UTF-16
			// strings replace them, so the two sides would read
			// different programs.
			t.Skip("invalid UTF-8")
		}
		g := gen.New(rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)))
		text := base
		if seed%8 != 0 {
			text = g.Program(base)
		}
		e.batch(t, text)
		e.stream(t, g.Chunks(text, 6))
		e.edit(t, text, g.Patch(text))
	})
}

func (e *env) batch(t *testing.T, text string) {
	t.Helper()
	want, err := e.o.Program(text)
	e.compare(t, "batch", text, want, err, func() *ol.Program { return ol.Parse(text, e.lib) }, nil)
}

func (e *env) stream(t *testing.T, chunks []string) {
	t.Helper()
	want, err := streamWant(e.o, chunks)
	text := strings.Join(chunks, "")
	e.compare(t, "stream "+quoteAll(chunks), text, want, err, func() *ol.Program {
		s := ol.NewStream(e.lib)
		for _, c := range chunks {
			s.Push(c)
		}
		return s.End()
	}, nil)
}

// edit compares the merged text (spec §7) and, as editing fixtures do, the
// summary of the merged program with its statement names.
func (e *env) edit(t *testing.T, program, patch string) {
	t.Helper()
	merged, err := e.o.Merge(program, patch)
	if err != nil {
		oracleFailed(t, err)
	}
	got := ol.Merge(program, patch)
	if got != merged {
		t.Errorf("merge %q\npatch %q\noracle %q\nours   %q", program, patch, merged, got)
		return
	}
	want, err := e.o.Edit(program, patch)
	e.compare(t, "edit", merged, want, err, func() *ol.Program { return ol.Parse(merged, e.lib) }, statementNames(merged))
}

// compare diffs the oracle's summary with ours.
func (e *env) compare(t *testing.T, mode, text string, want []byte, err error, parse func() *ol.Program, statements []string) {
	t.Helper()
	if err != nil {
		oracleFailed(t, err)
	}
	got := summarize(parse(), e.lib, statements)
	want, err = reconcile(want, got, text, e.names)
	if err != nil {
		t.Fatal(err)
	}
	diffs, err := fixture.Diff(want, got)
	if err != nil {
		t.Fatal(err)
	}
	if diffs != nil {
		t.Errorf("%s %q:\n  %s", mode, text, strings.Join(diffs, "\n  "))
	}
}

// oracleFailed skips an input lang-core cannot handle: nesting deeper than
// its recursive parser and evaluator go, or a program it expands
// exponentially. There is no reference result to compare with. Any other
// oracle error is a bug in the harness.
func oracleFailed(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, oracle.ErrTooDeep) || errors.Is(err, oracle.ErrTimeout) {
		t.Skip(err)
	}
	t.Fatal(err)
}

func quoteAll(ss []string) string {
	b, _ := json.Marshal(ss)
	return string(b)
}

// statementLine is how the upstream runner reads an edited program's
// statement names: each line matching /^(\$?\w+)\s*=(?!=)/.
var statementLine = regexp.MustCompile(`^(\$?\w+)\s*=`)

func statementNames(text string) []string {
	names := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		m := statementLine.FindStringSubmatchIndex(line)
		if len(m) < 4 || strings.HasPrefix(line[m[1]:], "=") {
			continue
		}
		names = append(names, line[m[2]:m[3]])
	}
	return names
}
