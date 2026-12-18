// Package gen writes random OpenUI Lang programs over the conformance fixture
// library (openui-lang/testdata/fixtures/1.0/library.json) for differential
// fuzzing: statements from the grammar of spec §1.6 using the library's
// components, refs, state, operators, member and index access, built-ins,
// actions, Query and Mutation, wrapped in the prose, fences and comments a
// model writes (spec §1.2) and cut off as a stream may be (spec §4).
//
// Names come from small pools so that statements collide, reference each
// other, form cycles and leave references unresolved.
package gen

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// maxDepth bounds expression nesting, well below the depth at which
// lang-core's recursive parser overflows Goja's stack.
const maxDepth = 4

var (
	refs   = []string{"root", "a", "b", "c", "t", "rows", "items", "go", "label", "data", "q", "m", "x", "page"}
	states = []string{"$n", "$s", "$sel", "$ok", "$list", "$query"}
	tools  = []string{"listTickets", "createTicket", "nope"}
	fields = []string{"rows", "n", "name", "label", "status", "data", "error", "length", "0", "1", "steps", "text"}
	// elementFields are lang-core's ElementNode fields, which member access
	// on a component leaks (an accepted divergence that weakens the
	// comparison of the whole program, so they are rare).
	elementFields = []string{"type", "props", "typeName", "partial"}
	words         = []string{"", "a", "B", "Go", "Save", "é", "10", "9", "x y", "open", "https://openui.com", "body", "heading", "green", "purple"}
)

// component is a library component and its positional params' kinds.
type component struct {
	name   string
	params []kind
}

// kind is what a generated argument should usually be.
type kind uint8

const (
	kText kind = iota
	kNumber
	kChildren
	kEnum
	kAction
	kBinding
	kAny
)

// library mirrors the fixture library's components in positional order.
var library = []component{
	{"Stack", []kind{kChildren, kEnum}},
	{"Card", []kind{kText, kChildren}},
	{"Text", []kind{kText, kEnum}},
	{"Tag", []kind{kText, kEnum}},
	{"Metric", []kind{kText, kNumber}},
	{"Button", []kind{kText, kAction, kEnum, kAction}},
	{"Form", []kind{kText, kChildren}},
	{"Input", []kind{kText, kText, kBinding, kAny}},
	{"Select", []kind{kText, kChildren, kBinding}},
	{"SelectItem", []kind{kText, kText}},
	{"Table", []kind{kChildren}},
	{"Col", []kind{kText, kAny}},
	{"Chart", []kind{kAny}}, // unknown to the library
}

var enums = []string{`"row"`, `"column"`, `"body"`, `"heading"`, `"gray"`, `"green"`, `"red"`, `"primary"`, `"secondary"`, `"purple"`}

// builtins are the functions of spec §3.4 plus the library's @Upper and an
// unknown one, with their arities.
var builtins = []struct {
	name  string
	arity int
}{
	{"Count", 1},
	{"First", 1},
	{"Last", 1},
	{"Sum", 1},
	{"Avg", 1},
	{"Min", 1},
	{"Max", 1},
	{"Sort", 3},
	{"Filter", 4},
	{"Round", 2},
	{"Abs", 1},
	{"Floor", 1},
	{"Ceil", 1},
	{"Upper", 1},
	{"Nope", 1},
}

var operators = []string{"+", "-", "*", "/", "%", "==", "!=", "<", ">", "<=", ">=", "&&", "||", "&", "|"}

// G generates programs from one random source.
type G struct {
	r *rand.Rand
	// refsLeft is how many more references to statements the statement
	// being written may make, and eachDepth how deep in @Each templates it
	// is. lang-core expands both exponentially (a chain of statements each
	// naming the next twice, nested @Each), so they are capped far below
	// what makes the oracle time out.
	refsLeft, eachDepth int
}

// Caps on refsLeft and eachDepth: with at most a dozen statements naming
// two others each, lang-core expands a few thousand nodes at worst.
const (
	maxStatementRefs = 2
	maxEachDepth     = 2
)

// New returns a generator drawing from r.
func New(r *rand.Rand) *G { return &G{r: r} }

func (g *G) n(k int) int       { return g.r.IntN(k) }
func (g *G) chance(p int) bool { return g.r.IntN(100) < p }

func pick[T any](g *G, xs []T) T { return xs[g.r.IntN(len(xs))] }

// Program writes a program that mixes base's lines (a fixture program or
// any text) with generated statements, then dresses it as model output.
func (g *G) Program(base string) string {
	var lines []string
	if base != "" {
		for line := range strings.SplitSeq(base, "\n") {
			if !g.chance(15) {
				lines = append(lines, line)
			}
		}
	}
	for range g.n(6) {
		i := g.n(len(lines) + 1)
		lines = append(lines[:i], append([]string{g.Statement()}, lines[i:]...)...)
	}
	return g.dress(strings.Join(lines, "\n"))
}

// Patch writes an edit-mode reply to program (spec §7): redefinitions of its
// statements, new ones and deletions, sometimes fenced in prose.
func (g *G) Patch(program string) string {
	names := statementNames(program)
	var lines []string
	for range g.n(4) + 1 {
		switch {
		case len(names) > 0 && g.chance(30):
			lines = append(lines, pick(g, names)+" = null")
		case len(names) > 0 && g.chance(50):
			name := pick(g, names)
			g.refsLeft = maxStatementRefs
			lines = append(lines, name+" = "+g.statementValue(name))
		default:
			lines = append(lines, g.Statement())
		}
	}
	patch := strings.Join(lines, "\n")
	if g.chance(20) {
		patch = "Sure, here is the change:\n```openui\n" + patch + "\n```\nDone."
	}
	if g.chance(5) {
		patch = ""
	}
	return patch
}

var statementLine = regexp.MustCompile(`(?m)^(\$?\w+)\s*=`)

func statementNames(text string) []string {
	var names []string
	for _, m := range statementLine.FindAllStringSubmatch(text, -1) {
		names = append(names, m[1])
	}
	return names
}

// Statement writes one statement of a random kind.
func (g *G) Statement() string {
	g.refsLeft = maxStatementRefs
	switch g.n(10) {
	case 0:
		return pick(g, states) + " = " + g.literal()
	case 1:
		return pick(g, refs) + " = Query(" + g.toolName() + ", " + g.object(2) + ", " + g.object(2) + ")"
	case 2:
		return pick(g, refs) + " = Mutation(" + g.toolName() + ", " + g.object(2) + ")"
	case 3:
		name := pick(g, refs)
		return name + " = " + g.expr(2) + "\n  ? " + g.expr(2) + "\n  : " + g.expr(2)
	case 4:
		return "root = Stack([" + g.args(4, kAny, 2) + "])"
	default:
		name := pick(g, refs)
		if g.chance(5) {
			name = pick(g, library).name
		}
		return name + " = " + g.statementValue(name)
	}
}

func (g *G) statementValue(name string) string {
	if strings.HasPrefix(name, "$") {
		return g.literal()
	}
	switch g.n(4) {
	case 0:
		return g.action(2)
	case 1:
		return g.expr(maxDepth)
	default:
		return g.component(maxDepth)
	}
}

func (g *G) toolName() string { return strconv.Quote(pick(g, tools)) }

// expr writes an expression nested at most depth levels.
func (g *G) expr(depth int) string {
	if depth <= 0 || g.chance(25) {
		return g.leaf()
	}
	d := depth - 1
	switch g.n(16) {
	case 0, 1:
		return g.component(d)
	case 2:
		return g.list(d)
	case 3:
		return g.object(d)
	case 4:
		return g.expr(d) + " " + pick(g, operators) + " " + g.expr(d)
	case 5:
		return g.expr(d) + " ? " + g.expr(d) + " : " + g.expr(d)
	case 6:
		return pick(g, []string{"!", "-", "!!"}) + g.expr(d)
	case 7:
		if g.chance(3) {
			return g.postfix(d) + "." + pick(g, elementFields)
		}
		return g.postfix(d) + "." + pick(g, fields)
	case 8:
		return g.postfix(d) + "[" + g.expr(d) + "]"
	case 9:
		return "(" + g.expr(d) + ")"
	case 10, 11:
		return g.builtin(d)
	case 12:
		return g.each(d)
	case 13:
		return g.action(d)
	case 14:
		return "Query(" + g.toolName() + ", {}, " + g.object(d) + ")"
	default:
		return g.ref()
	}
}

// postfix writes an operand that member access binds to as written.
func (g *G) postfix(depth int) string {
	switch g.n(5) {
	case 0:
		return g.list(depth)
	case 1:
		return g.object(depth)
	case 2:
		return g.component(depth)
	default:
		return g.ref()
	}
}

func (g *G) ref() string {
	if g.chance(40) {
		return pick(g, states)
	}
	if g.chance(10) {
		return "missing"
	}
	if g.refsLeft == 0 {
		return pick(g, states)
	}
	g.refsLeft--
	return pick(g, refs)
}

func (g *G) leaf() string {
	if g.chance(40) {
		return g.ref()
	}
	return g.literal()
}

func (g *G) literal() string {
	switch g.n(8) {
	case 0:
		return pick(g, []string{"true", "false", "null"})
	case 1, 2:
		return g.number()
	case 3:
		return "[" + g.number() + ", " + g.str() + "]"
	case 4:
		return "{rows: [{n: " + g.number() + ", name: " + g.str() + "}], label: " + g.str() + "}"
	default:
		return g.str()
	}
}

func (g *G) number() string {
	switch g.n(6) {
	case 0:
		return "-" + strconv.Itoa(g.n(10))
	case 1:
		return strconv.Itoa(g.n(100)) + "." + strconv.Itoa(g.n(100))
	case 2:
		return pick(g, []string{"1e3", "2E-2", "0", "007", "1e", "1."})
	default:
		return strconv.Itoa(g.n(20))
	}
}

func (g *G) str() string {
	w := pick(g, words)
	switch g.n(8) {
	case 0:
		return `'` + strings.ReplaceAll(w, "'", `\'`) + `\'s\n'`
	case 1:
		return `"` + w + `\"q\\\t\u0041"`
	case 2:
		return `"` + w + " // no comment # here" + `"`
	case 3:
		return `"line` + "\n" + w + `"`
	default:
		return strconv.Quote(w)
	}
}

// args writes up to n comma-optional arguments of kind k.
func (g *G) args(n int, k kind, depth int) string {
	var b strings.Builder
	for i := range g.n(n + 1) {
		if i > 0 {
			b.WriteString(pick(g, []string{", ", " ", ",\n  ", ","}))
		}
		b.WriteString(g.arg(k, depth))
	}
	if g.chance(10) {
		b.WriteString(",")
	}
	return b.String()
}

func (g *G) arg(k kind, depth int) string {
	if g.chance(15) {
		return g.expr(depth)
	}
	switch k {
	case kText:
		if g.chance(30) {
			return g.expr(depth)
		}
		return g.str()
	case kNumber:
		return g.number()
	case kChildren:
		return "[" + g.args(3, kAny, depth) + "]"
	case kEnum:
		return pick(g, enums)
	case kAction:
		return g.action(depth)
	case kBinding:
		return pick(g, states)
	case kAny:
		if g.chance(50) {
			return g.component(depth)
		}
	}
	return g.expr(depth)
}

func (g *G) component(depth int) string {
	if depth <= 0 {
		return `Text(` + g.str() + `)`
	}
	c := pick(g, library)
	var b strings.Builder
	b.WriteString(c.name + "(")
	n := len(c.params)
	if g.chance(20) {
		n = g.n(n + 2) // missing or excess args
	}
	for i := range n {
		if i > 0 {
			b.WriteString(", ")
		}
		switch {
		case i >= len(c.params):
			b.WriteString(g.expr(depth - 1))
		case i > 0 && g.chance(15):
			b.WriteString("null")
		default:
			b.WriteString(g.arg(c.params[i], depth-1))
		}
	}
	b.WriteString(")")
	return b.String()
}

func (g *G) list(depth int) string { return "[" + g.args(3, kAny, depth) + "]" }

func (g *G) object(depth int) string {
	var b strings.Builder
	b.WriteString("{")
	for i := range g.n(3) {
		if i > 0 {
			b.WriteString(pick(g, []string{", ", " ", ",\n"}))
		}
		b.WriteString(pick(g, []string{"rows", "n", "name", `"quoted key"`, "2", "$s", "Card", "status", "title", "steps", "type"}))
		b.WriteString(": ")
		if depth <= 0 {
			b.WriteString(g.leaf())
		} else {
			b.WriteString(g.expr(depth - 1))
		}
	}
	b.WriteString("}")
	return b.String()
}

func (g *G) builtin(depth int) string {
	f := pick(g, builtins)
	arity := f.arity
	if g.chance(15) {
		arity = g.n(arity + 2)
	}
	var b strings.Builder
	b.WriteString("@" + f.name + "(")
	for i := range arity {
		if i > 0 {
			b.WriteString(", ")
		}
		switch {
		case f.name == "Sort" && i == 2:
			b.WriteString(pick(g, []string{`"asc"`, `"desc"`, `""`}))
		case f.name == "Filter" && i == 2:
			b.WriteString(pick(g, []string{`"=="`, `"!="`, `">"`, `"<"`, `">="`, `"<="`, `"contains"`, `"bogus"`}))
		case (f.name == "Sort" || f.name == "Filter") && i == 1:
			b.WriteString(strconv.Quote(pick(g, fields[:5])))
		default:
			b.WriteString(g.expr(depth))
		}
	}
	b.WriteString(")")
	return b.String()
}

// each writes @Each(array, "v", template) with the loop variable used in the
// template, as spec §3.5 has it.
func (g *G) each(depth int) string {
	if g.eachDepth == maxEachDepth {
		return g.list(depth)
	}
	v := pick(g, []string{"it", "row", "a"})
	array := g.expr(depth)
	g.eachDepth++
	defer func() { g.eachDepth-- }()
	var tmpl string
	switch g.n(6) {
	case 0:
		tmpl = `Text(` + v + `.name)`
	case 1:
		tmpl = `Tag(` + v + ` + "")`
	case 2:
		tmpl = `Card(` + v + `.label, [Text(` + v + `.status)])`
	case 3:
		tmpl = `Button(` + v + `.name, @Set($sel, ` + v + `.name))`
	case 4:
		tmpl = v + ".n * 2"
	default:
		tmpl = g.expr(depth)
	}
	return "@Each(" + array + ", " + strconv.Quote(v) + ", " + tmpl + ")"
}

// action writes an action expression (spec §6.3): a single step, a custom
// action, or Action([...]) of steps and stray values.
func (g *G) action(depth int) string {
	if g.chance(35) {
		return g.step(depth)
	}
	open := pick(g, []string{"Action([", "@Action([", "["})
	var b strings.Builder
	b.WriteString(open)
	for i := range g.n(4) {
		if i > 0 {
			b.WriteString(", ")
		}
		if g.chance(85) {
			b.WriteString(g.step(depth))
		} else {
			b.WriteString(g.expr(depth))
		}
	}
	b.WriteString("]")
	if open != "[" {
		b.WriteString(")")
	}
	return b.String()
}

func (g *G) step(depth int) string {
	d := max(depth-1, 0)
	switch g.n(8) {
	case 0:
		return "@Set(" + pick(g, states) + ", " + g.expr(d) + ")"
	case 1:
		return "@Reset(" + pick(g, states) + pick(g, []string{"", ", " + pick(g, states)}) + ")"
	case 2:
		return "@Run(" + pick(g, refs) + ")"
	case 3:
		return "@ToAssistant(" + g.str() + pick(g, []string{"", ", " + g.expr(d)}) + ")"
	case 4:
		return "@OpenUrl(" + g.str() + ")"
	case 5:
		return "@CopyToClipboard(" + g.arg(kText, d) + ")"
	case 6:
		return g.ref()
	default:
		return "@ToAssistant(" + g.str() + ")"
	}
}

// dress wraps program text as model output may: comments, fences and prose
// (spec §1.2), and sometimes cuts it off mid-stream (spec §4).
func (g *G) dress(text string) string {
	if g.chance(20) {
		lines := strings.Split(text, "\n")
		i := g.n(len(lines) + 1)
		comment := pick(g, []string{"// a note", "# heading", "   // indented"})
		lines = append(lines[:i], append([]string{comment}, lines[i:]...)...)
		text = strings.Join(lines, "\n")
	}
	if g.chance(10) {
		text += " // trailing"
	}
	switch g.n(12) {
	case 0:
		text = "Here is your page:\n```openui\n" + text + "\n```\nEnjoy."
	case 1:
		text = "```\n" + text // never closed
	case 2:
		text = "Prose first.\n" + text
	case 3:
		text = "```openui\n" + text + "\n```\n```js\nconst x = 1\n```"
	}
	if g.chance(15) {
		text = truncate(text, g.n(len(text)+1))
	}
	return text
}

// Chunks splits text into up to n chunks at random rune boundaries, some
// of them empty, as a stream may deliver it.
func (g *G) Chunks(text string, n int) []string {
	cuts := make([]int, 0, n)
	for range g.n(n) {
		cuts = append(cuts, g.n(len(text)+1))
	}
	cuts = append(cuts, len(text))
	slices.Sort(cuts)
	chunks := make([]string, 0, len(cuts))
	prev := 0
	for _, c := range cuts {
		c = max(runeStart(text, c), prev)
		chunks = append(chunks, text[prev:c])
		prev = c
	}
	chunks[len(chunks)-1] += text[prev:]
	return chunks
}

// truncate cuts text at the rune boundary at or before i.
func truncate(text string, i int) string { return text[:runeStart(text, i)] }

// runeStart moves i back to the start of the rune it falls in, so a cut
// never leaves invalid UTF-8, which Go and JavaScript strings carry
// differently.
func runeStart(text string, i int) int {
	for i > 0 && i < len(text) && !utf8.RuneStart(text[i]) {
		i--
	}
	return i
}
