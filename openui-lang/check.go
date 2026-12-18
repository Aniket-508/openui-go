package openuilang

import (
	"slices"
	"strings"
)

// Checking a program before a host keeps it: the parser's problems, the
// runtime's at the page's defaults, and what the host does not allow. The
// problems go back to the model that wrote the program (spec §8.3).

// Policy is what a program may use beyond its library. The zero Policy
// allows everything, as OpenUI specifies.
type Policy struct {
	// NoMutations forbids Mutation statements (spec §6.2).
	NoMutations bool
	// NoRun forbids @Run (spec §6.3).
	NoRun bool
	// Tools lists the tools a Query may call by name (spec §6.4). Nil
	// allows any tool; an empty list allows none.
	Tools []string
	// Hint is told to the model with a forbidden Mutation or @Run, such as
	// what the page may do instead.
	Hint string
}

// Check parses text against lib and returns the program with every problem
// found (spec §8): the parser's, the runtime's with the state and query
// results at their defaults, and "not-allowed" or "unknown-tool" for what
// policy forbids. A nil lib knows only the built-ins. Library functions are
// not run: they read as null. Parsing and evaluating share one budget of
// maxSteps.
func Check(text string, lib *Library, policy Policy) (*Program, []Problem) {
	if lib == nil {
		lib = builtinLibrary()
	}
	b := newBudget()
	p := parse(text, lib, b)
	// Parsing reported running out already.
	parsed := b.exhausted()
	r := report{lib: lib}
	for _, s := range p.stmts.all() {
		id := s.id
		r.current = id
		switch {
		case s.kind == stmtMutation && policy.NoMutations:
			r.push("Mutation", "", notAllowed{policy.Hint})
		case s.kind == stmtQuery && policy.Tools != nil:
			checkTool(&r, p, id, policy.Tools)
		}
		if policy.NoRun && callsRun(s.expr) {
			r.push("Run", "", notAllowed{policy.Hint})
		}
	}
	h := &defaultsPage{p: p, lib: lib, idle: make(map[string]*Map), defaults: newQueryDefaults(p.queries), budget: b}
	e := newEvaluator(lib, h, b)
	e.evaluateRoot(p)
	problems := slices.Concat(p.Errors, r.errors, e.problems)
	if parsed {
		return p, problems
	}
	return p, b.problems(problems)
}

// checkTool checks the tool of the query statement id against tools.
func checkTool(r *report, p *Program, id string, tools []string) {
	for i := range p.queries {
		if p.queries[i].id != id {
			continue
		}
		tool, ok := p.queries[i].tool.(strNode)
		switch {
		case !ok:
			r.push("Query", "/tool", notAllowed{`A Query's tool is a string literal, e.g. Query("runs", {}, [])`})
		case !slices.Contains(tools, tool.v):
			r.push(tool.v, "/tool", unknownTool{tools})
		}
		return
	}
}

// callsRun reports an @Run call anywhere in n.
func callsRun(n node) bool {
	found := false
	walk(n, func(x node) {
		if c, ok := x.(callNode); ok && !c.fn && c.name == "Run" {
			found = true
		}
	})
	return found
}

// defaultsPage is the page before anything happened: state at its
// defaults, queries showing their defaults and mutations idle, as the
// fixtures' runner evaluates a program at stream end.
type defaultsPage struct {
	p   *Program
	lib *Library
	// idle holds each mutation's result, made on its first read.
	idle     map[string]*Map
	defaults queryDefaults
	budget   *budget
}

func (h *defaultsPage) state(name string) Value {
	v, _ := h.p.State.Get(name)
	return v
}

func (h *defaultsPage) result(name string) Value {
	if slices.ContainsFunc(h.p.mutations, func(m mutationInfo) bool { return m.id == name }) {
		if h.idle[name] == nil {
			h.idle[name] = mutationResult("idle", nil, nil)
		}
		return h.idle[name]
	}
	return h.defaults.get(name, func(n node) Value {
		return newEvaluator(h.lib, h, h.budget).eval(n, false)
	})
}

func (*defaultsPage) function(string, *Map) (Value, error) { return nil, nil }

// FormatProblems writes problems one per line for the model that wrote the
// program (spec §8.3): "statement: [code] at path message (hint)", the
// parts a problem lacks left out.
func FormatProblems(problems []Problem) string {
	var b strings.Builder
	for i := range problems {
		p := &problems[i]
		if i > 0 {
			b.WriteByte('\n')
		}
		if p.StatementID != "" {
			b.WriteString(p.StatementID + ": ")
		}
		b.WriteString("[" + p.Code + "]")
		if p.Path != "" {
			b.WriteString(" at " + p.Path)
		}
		b.WriteString(" " + p.Message)
		if p.Hint != "" {
			b.WriteString(" (" + p.Hint + ")")
		}
	}
	return b.String()
}
