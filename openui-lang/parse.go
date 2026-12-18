package openuilang

import (
	"errors"
	"slices"
)

// Parsing a program (spec §2): statements classified, the entry picked,
// references resolved, and what the page needs to run gathered: state
// defaults, queries and mutations. This follows lang-core's
// parser/parser.ts.

// stmtKind is what a statement declares (spec §2.1).
type stmtKind uint8

const (
	stmtValue stmtKind = iota
	stmtState
	stmtQuery
	stmtMutation
)

// statement is a classified statement.
type statement struct {
	id   string
	kind stmtKind
	// expr is the statement's expression: a state's initial value, or the
	// Query or Mutation call itself.
	expr node
}

// classify classifies a statement by its name and expression. A Query or
// Mutation call wins over a $name, as in lang-core.
func classify(raw rawStatement, expr node) statement {
	s := statement{id: raw.id, expr: expr}
	switch c, _ := expr.(callNode); {
	case c.name == "Query":
		s.kind = stmtQuery
	case c.name == "Mutation":
		s.kind = stmtMutation
	case raw.state:
		s.kind = stmtState
	}
	return s
}

// parseStatements returns the statements of prepared text, each parsed.
func parseStatements(text string) []statement {
	raws := splitStatements(tokenize(text))
	out := make([]statement, len(raws))
	for i, raw := range raws {
		out[i] = classify(raw, parseExpression(raw.tokens))
	}
	return out
}

// stmtTable holds statements by name in the order first declared. A later
// statement of the same name replaces the earlier one in its place (spec
// §2.1), as a JavaScript Map's set does.
type stmtTable struct {
	order []string
	byID  map[string]statement
}

func (t *stmtTable) set(s statement) {
	if t.byID == nil {
		t.byID = make(map[string]statement)
	}
	if _, ok := t.byID[s.id]; !ok {
		t.order = append(t.order, s.id)
	}
	t.byID[s.id] = s
}

func (t *stmtTable) has(id string) bool {
	_, ok := t.byID[id]
	return ok
}

func (t *stmtTable) clone() stmtTable {
	out := stmtTable{order: slices.Clone(t.order), byID: make(map[string]statement, len(t.byID))}
	for k, v := range t.byID {
		out.byID[k] = v
	}
	return out
}

// queryInfo is a materialized `name = Query(tool, args, defaults,
// refreshSeconds)` (spec §6.1). Absent args are nil.
type queryInfo struct {
	id                            string
	tool, args, defaults, refresh node
	// deps are the $names its args read: a change refetches it.
	deps []string
	// waitsFor are the queries whose results its tool or args read.
	waitsFor []string
}

// mutationInfo is a materialized `name = Mutation(tool, args)` (spec §6.2).
type mutationInfo struct {
	id         string
	tool, args node
}

// Program is a parsed OpenUI Lang program (spec §2): the tree to render
// and what went wrong. Parse and [Stream] return one; it is not modified
// afterwards.
type Program struct {
	// Root is the entry's component tree before evaluation (spec §2.2), or
	// nil when nothing renders or only the runtime can pick the entry.
	Root *Element
	// Incomplete reports text that ended inside a string or a bracket, which
	// was closed to parse it (spec §4).
	Incomplete bool
	// Unresolved lists the references that name no statement, or that close
	// a cycle (spec §2.3), in the order met.
	Unresolved []string
	// Orphans lists the value statements the entry never reaches (spec §2.4).
	Orphans []string
	// Errors are the parser's problems (spec §8).
	Errors []Problem
	// State holds each $name's default (spec §5.1), declared ones first.
	State *Map

	// rootExpr is an entry only the runtime can pick, such as
	// `root = $t ? A : B`.
	rootExpr  node
	queries   []queryInfo
	mutations []mutationInfo
	// cycles lists the queries that read each other's results (spec §6.1):
	// they never run.
	cycles []string
	stmts  stmtTable
}

// StatementNames returns the program's statement names in the order first
// declared.
func (p *Program) StatementNames() []string { return slices.Clone(p.stmts.order) }

// Queries returns the names of the program's Query statements (spec §6.1),
// in declaration order.
func (p *Program) Queries() []string {
	out := make([]string, len(p.queries))
	for i := range p.queries {
		out[i] = p.queries[i].id
	}
	return out
}

// Mutations returns the names of the program's Mutation statements (spec
// §6.2), in declaration order. A host uses it to tell an @Run that changes
// data, which a form should validate first, from one that only reloads a
// Query.
func (p *Program) Mutations() []string {
	out := make([]string, len(p.mutations))
	for i, m := range p.mutations {
		out[i] = m.id
	}
	return out
}

func emptyProgram(incomplete bool) *Program {
	return &Program{Incomplete: incomplete, State: NewMap(0)}
}

// Parse parses a whole program text against lib (spec §1–§2). A nil lib
// knows only the built-ins. Parse never fails: what it cannot use is
// reported in the program's Errors, Unresolved and Orphans.
func Parse(text string, lib *Library) *Program {
	if lib == nil {
		lib = builtinLibrary()
	}
	prepared := prepare(text)
	if prepared == "" {
		return emptyProgram(true)
	}
	closed, incomplete := autoClose(prepared)
	list := parseStatements(closed)
	if len(list) == 0 {
		return emptyProgram(incomplete)
	}
	var t stmtTable
	for _, s := range list {
		t.set(s)
	}
	return build(t, incomplete, lib, nil)
}

// partialRef is a $name ending streamed text, which may still grow ($d of
// $dishes), and the pending statements it is in: it declares no state yet.
type partialRef struct {
	name       string
	statements map[string]bool
}

// componentCall returns the name of a call to a library component: not an
// @ call, a built-in, Query or Mutation.
func componentCall(n node) (string, bool) {
	c, ok := n.(callNode)
	if !ok || c.fn || isBuiltin(c.name) || isReserved(c.name) {
		return "", false
	}
	return c.name, true
}

// pickEntry returns the entry statement (spec §2.2): root, else the first
// value statement that calls the root component, which is a fallback.
func pickEntry(t *stmtTable, rootName string) (id string, fallback, ok bool) {
	if t.has("root") {
		return "root", false, true
	}
	for _, id := range t.order {
		s := t.byID[id]
		if name, ok := componentCall(s.expr); ok && s.kind == stmtValue && name == rootName {
			return id, true, true
		}
	}
	return "", false, false
}

// build materializes the statements of t into a program (spec §2.2–§2.4).
func build(t stmtTable, incomplete bool, lib *Library, partial *partialRef) *Program {
	entry, fallback, hasEntry := pickEntry(&t, lib.Root())
	syms := make(map[string]node, len(t.byID))
	for id, s := range t.byID {
		syms[id] = s.expr
	}
	m := newMaterializer(syms, lib, incomplete)
	for _, id := range t.order {
		if t.byID[id].kind == stmtValue && (!hasEntry || id != entry) {
			m.unreached[id] = true
		}
	}
	p := &Program{Incomplete: incomplete, stmts: t}
	m.rep.current = entry
	if hasEntry {
		switch v := m.value(syms[entry]).(type) {
		case *Element:
			p.Root = withStatement(v, entry)
		case exprValue:
			if containsComponent(v.node) {
				p.rootExpr = v.node
			}
		}
	}
	p.State = m.declarations(p, &t)
	for _, cycle := range queryCycles(p.queries) {
		for _, id := range cycle {
			if !slices.Contains(p.cycles, id) {
				p.cycles = append(p.cycles, id)
			}
		}
		m.within(cycle[0], func() { m.rep.push("Query", "", queryCycle{cycle}) })
	}
	autoDeclare(p.State, &t, partial)

	m.rep.current = entry
	root := lib.Root()
	switch {
	case !hasEntry:
		m.rep.push(root, "", noRoot{noRootMissing})
	case p.Root == nil && p.rootExpr == nil && !resolvesToComponent(syms[entry], syms):
		m.rep.push(root, "", noRoot{noRootNotComponent})
	case fallback && p.Root != nil:
		m.rep.push(root, "", noRoot{noRootFallback})
	case fallback:
		m.rep.push(root, "", noRoot{noRootMissing})
	}
	if hasEntry {
		for _, id := range t.order {
			if m.unreached[id] {
				p.Orphans = append(p.Orphans, id)
			}
		}
	}
	p.Unresolved = m.unresolved
	p.Errors = m.rep.errors
	return p
}

// declarations materializes the state, Query and Mutation statements into
// p, returning the declared state defaults. As in lang-core, problems in a
// state default name the entry statement.
func (m *materializer) declarations(p *Program, t *stmtTable) *Map {
	state := NewMap(0)
	for _, id := range t.order {
		s := t.byID[id]
		switch s.kind {
		case stmtState:
			state.Set(id, stateDefault(m.value(s.expr), state, m.lib))
		case stmtQuery:
			args := m.callArgsOf(s)
			q := queryInfo{id: id, tool: at(args, 0), args: at(args, 1), defaults: at(args, 2), refresh: at(args, 3)}
			q.deps = stateRefs(q.args)
			q.waitsFor = queryReads(q.tool, q.args)
			p.queries = append(p.queries, q)
		case stmtMutation:
			args := m.callArgsOf(s)
			p.mutations = append(p.mutations, mutationInfo{id: id, tool: at(args, 0), args: at(args, 1)})
		case stmtValue:
		}
	}
	return state
}

// callArgsOf materializes a Query or Mutation statement's args as
// expressions, problems naming the statement.
func (m *materializer) callArgsOf(s statement) []node {
	var out []node
	m.within(s.id, func() { out = m.exprs(s.expr.(callNode).args, nil) })
	return out
}

func at(ns []node, i int) node {
	if i < len(ns) {
		return ns[i]
	}
	return nil
}

// autoDeclare declares with null every $name used and not declared
// (spec §5.1), except a partialRef in the statements it ends.
func autoDeclare(state *Map, t *stmtTable, partial *partialRef) {
	for _, id := range t.order {
		walk(t.byID[id].expr, func(n node) {
			s, ok := n.(stateNode)
			if !ok {
				return
			}
			if partial != nil && partial.name == s.name && partial.statements[id] {
				return
			}
			if _, ok := state.Get(s.name); !ok {
				state.Set(s.name, nil)
			}
		})
	}
}

// stateRefs lists the $names n reads, each once, in the order met.
func stateRefs(n node) []string {
	var out []string
	if n == nil {
		return nil
	}
	walk(n, func(x node) {
		if s, ok := x.(stateNode); ok && !slices.Contains(out, s.name) {
			out = append(out, s.name)
		}
	})
	return out
}

// queryReads lists the queries whose results ns read, each once.
func queryReads(ns ...node) []string {
	var out []string
	for _, n := range ns {
		if n == nil {
			continue
		}
		walk(n, func(x node) {
			if r, ok := x.(resultNode); ok && !r.mutation && !slices.Contains(out, r.name) {
				out = append(out, r.name)
			}
		})
	}
	return out
}

// queryCycles finds the loops of queries that read each other's results,
// directly or around a loop, members in statement order.
func queryCycles(queries []queryInfo) [][]string {
	order := make(map[string]int, len(queries))
	for i := range queries {
		order[queries[i].id] = i
	}
	done := make(map[string]bool, len(queries))
	var path []string
	var cycles [][]string
	var walkQuery func(id string)
	walkQuery = func(id string) {
		path = append(path, id)
		for _, dep := range queries[order[id]].waitsFor {
			if i := slices.Index(path, dep); i >= 0 {
				cycle := slices.Clone(path[i:])
				slices.SortStableFunc(cycle, func(a, b string) int { return order[a] - order[b] })
				cycles = append(cycles, cycle)
			} else if _, ok := order[dep]; ok && !done[dep] {
				walkQuery(dep)
			}
		}
		path = path[:len(path)-1]
		done[id] = true
	}
	for i := range queries {
		if id := queries[i].id; !done[id] {
			walkQuery(id)
		}
	}
	return cycles
}

// containsComponent reports an expression that can produce a component,
// such as `$t ? A : B`.
func containsComponent(n node) bool {
	found := false
	walk(n, func(x node) {
		if _, ok := componentCall(x); ok {
			found = true
		}
	})
	return found
}

// resolvesToComponent follows references from the entry's expression and
// reports whether they end at a component call: one that did not render
// was dropped by validation, which is not a no-root problem.
func resolvesToComponent(n node, syms map[string]node) bool {
	seen := make(map[string]bool)
	for {
		r, ok := n.(refNode)
		if !ok || seen[r.name] {
			break
		}
		seen[r.name] = true
		n = syms[r.name]
	}
	_, ok := componentCall(n)
	return ok
}

// stateDefault works out a state default once (spec §5.1), with the
// built-ins and the defaults declared above it; query results read null.
// A default calling anything but a built-in function is null, since
// library functions only exist in the client.
func stateDefault(v Value, declared *Map, lib *Library) Value {
	switch v := v.(type) {
	case exprValue:
		if !onlyBuiltinFunctions(v.node, lib) {
			return nil
		}
		e := evaluator{lib: lib, host: defaultsHost{declared}}
		return e.eval(v.node, false)
	case List:
		out := make(List, len(v))
		for i, item := range v {
			out[i] = stateDefault(item, declared, lib)
		}
		return out
	case *Map:
		out := NewMap(v.Len())
		for k, item := range v.All() {
			out.Set(k, stateDefault(item, declared, lib))
		}
		return out
	}
	return v
}

func onlyBuiltinFunctions(n node, lib *Library) bool {
	ok := true
	walk(n, func(x node) {
		if c, isCall := x.(callNode); isCall {
			if def := lib.call(c.name); def == nil || !def.builtin || def.kind != kindFunction {
				ok = false
			}
		}
	})
	return ok
}

// defaultsHost reads the state defaults declared so far.
type defaultsHost struct{ declared *Map }

func (h defaultsHost) state(name string) Value {
	v, _ := h.declared.Get(name)
	return v
}

func (defaultsHost) result(string) Value { return nil }

// function is never called: stateDefault evaluates built-ins only.
func (defaultsHost) function(name string, _ *Map) (Value, error) {
	return nil, errors.New("@" + name + " does not run in a state default")
}
