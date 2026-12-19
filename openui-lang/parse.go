package openuilang

import (
	"errors"
	"iter"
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
// If a state name is still growing, note the statement whose first read
// of that name is the partial one. An earlier read still declares it.
func parseStatements(tokens []token, partial *partialRef, refs *[]node) []statement {
	raws := splitStatements(tokens)
	out := make([]statement, len(raws))
	for i, raw := range raws {
		p := exprParser{refs: refs}
		if partial != nil {
			p.findState = partial.name
		}
		out[i] = classify(raw, p.parse(raw.tokens))
		if partial != nil && p.firstRead == partial.start {
			partial.statement = raw.id
		}
	}
	return out
}

// stmtTable collects statements by name in the order first declared. A
// later statement of the same name replaces the earlier one in its place
// (spec §2.1), as a JavaScript Map's set does. A stream adds its completed
// statements to one as they arrive.
type stmtTable struct {
	list  []statement
	index map[string]int
	// shared reports that programs hold list, so a replacement copies it.
	shared bool
	// states lists the $names the statements read, each once, in the order
	// met, once seen is made: a replacement drops both, to be met again.
	states []string
	seen   map[string]bool
}

// set adds s, reporting whether it replaced a statement.
func (t *stmtTable) set(s statement) bool {
	if i, ok := t.index[s.id]; ok {
		if t.shared {
			t.list, t.shared = slices.Clone(t.list), false
		}
		t.list[i] = s
		t.states, t.seen = nil, nil
		return true
	}
	if t.index == nil {
		t.index = make(map[string]int)
	}
	t.index[s.id] = len(t.list)
	t.list = append(t.list, s)
	if t.seen != nil {
		t.meetStates(s)
	}
	return false
}

func (t *stmtTable) has(id string) bool {
	_, ok := t.index[id]
	return ok
}

// stateNames returns the $names the statements read, each once, in the
// order met.
func (t *stmtTable) stateNames() []string {
	if t.seen == nil {
		t.seen = make(map[string]bool)
		for _, s := range t.list {
			t.meetStates(s)
		}
	}
	return t.states
}

func (t *stmtTable) meetStates(s statement) {
	walk(s.expr, func(n node) {
		if x, ok := n.(stateNode); ok && !t.seen[x.name] {
			t.seen[x.name] = true
			t.states = append(t.states, x.name)
		}
	})
}

// with returns t's statements with pending laid over them. Later changes
// to t leave them alone.
func (t *stmtTable) with(pending []statement) statements {
	t.shared = true
	n := len(t.list)
	s := statements{done: t.list[:n:n], len: n}
	for _, p := range pending {
		if j := slices.IndexFunc(s.pending, func(q statement) bool { return q.id == p.id }); j >= 0 {
			s.pending[j] = p
			continue
		}
		at, ok := t.index[p.id]
		if !ok {
			at = s.len
			s.len++
		}
		s.pending = append(s.pending, p)
		s.at = append(s.at, at)
	}
	return s
}

// statements are a program's statements in the order first declared: the
// completed ones, which the programs of a stream share, and the pending
// ones laid over them, each in the place of the completed one of its name
// or after them all.
type statements struct {
	done    []statement
	pending []statement
	// at holds each pending statement's position.
	at  []int
	len int
}

// get returns the statement at position i.
func (s *statements) get(i int) statement {
	if j := slices.Index(s.at, i); j >= 0 {
		return s.pending[j]
	}
	return s.done[i]
}

// all yields the statements with their positions.
func (s *statements) all() iter.Seq2[int, statement] {
	return func(yield func(int, statement) bool) {
		for i := range s.len {
			if !yield(i, s.get(i)) {
				return
			}
		}
	}
}

// completed reports that the statement at position i is a completed one.
func (s *statements) completed(i int) bool {
	return i < len(s.done) && !slices.Contains(s.at, i)
}

// replaces reports a pending statement in the place of a completed one.
func (s *statements) replaces() bool {
	return slices.ContainsFunc(s.at, func(at int) bool { return at < len(s.done) })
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
// afterwards. Its values are shared with the other programs of its stream,
// so they are only to be read.
type Program struct {
	// Root is the entry's component tree before evaluation (spec §2.2), or
	// nil when nothing renders or only the runtime can pick the entry. A
	// prop that only the runtime can work out ($name, a query result, an
	// operator or a built-in call) holds a value of an unexported type,
	// which MarshalJSON writes as null: render the tree [Runtime.Tree]
	// returns, which holds only the documented [Value] types.
	Root *Element
	// Incomplete reports text that ended inside a string or a bracket, which
	// was closed to parse it (spec §4). Text with nothing left once
	// prepared (spec §1.2), such as "" or only comments, is incomplete too,
	// as in lang-core.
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
	stmts  statements
}

// StatementNames returns the program's statement names in the order first
// declared.
func (p *Program) StatementNames() []string {
	out := make([]string, 0, p.stmts.len)
	for _, s := range p.stmts.all() {
		out = append(out, s.id)
	}
	return out
}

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
	return parse(text, lib, newBudget())
}

// parse is Parse with the budget its state defaults share: Check goes on
// spending it on the root.
func parse(text string, lib *Library, b *budget) *Program {
	prepared := prepare(text)
	if prepared == "" {
		return emptyProgram(true)
	}
	closed, incomplete := autoClose(prepared)
	list := parseStatements(tokenize(closed), nil, nil)
	if len(list) == 0 {
		return emptyProgram(incomplete)
	}
	var t stmtTable
	for _, s := range list {
		t.set(s)
	}
	return build(&t, nil, nil, incomplete, lib, newMemoCache(), b)
}

// partialRef is a $name ending streamed text, which may still grow ($d of
// $dishes), its byte offset and the statement where it declares no state yet.
type partialRef struct {
	name      string
	start     int
	statement string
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

// pickEntry returns the position of the entry statement (spec §2.2): root,
// else the first value statement that calls the root component, which is a
// fallback.
func (m *materializer) pickEntry() (pos int, fallback, ok bool) {
	if _, pos, ok := m.lookup("root"); ok {
		return pos, false, true
	}
	rootName := m.lib.Root()
	for i, s := range m.stmts.all() {
		if name, ok := componentCall(s.expr); ok && s.kind == stmtValue && name == rootName {
			return i, true, true
		}
	}
	return 0, false, false
}

// build materializes t's statements, with pending laid over them, into a
// program (spec §2.2–§2.4). memo keeps what earlier builds of a stream
// materialized; the state defaults share b.
func build(t *stmtTable, pending []statement, partial *partialRef, incomplete bool, lib *Library, memo *memoCache, b *budget) *Program {
	p := &Program{Incomplete: incomplete, stmts: t.with(pending)}
	m := newMaterializer(&p.stmts, t.index, lib, incomplete, memo)
	entryPos, fallback, hasEntry := m.pickEntry()
	var entry statement
	if hasEntry {
		entry = p.stmts.get(entryPos)
		m.rep.current = entry.id
		switch v := m.value(entry.expr).(type) {
		case *Element:
			p.Root = withStatement(v, entry.id)
		case exprValue:
			if containsComponent(v.node) {
				p.rootExpr = v.node
			}
		}
	}
	p.State = m.declarations(p, b)
	for _, cycle := range queryCycles(p.queries) {
		for _, id := range cycle {
			if !slices.Contains(p.cycles, id) {
				p.cycles = append(p.cycles, id)
			}
		}
		m.within(cycle[0], func() { m.rep.push("Query", "", queryCycle{cycle}) })
	}
	autoDeclare(p.State, t, &p.stmts, partial)

	m.rep.current = entry.id
	root := lib.Root()
	switch {
	case !hasEntry:
		m.rep.push(root, "", noRoot{noRootMissing})
	case p.Root == nil && p.rootExpr == nil && !m.resolvesToComponent(entry.expr):
		m.rep.push(root, "", noRoot{noRootNotComponent})
	case fallback && p.Root != nil:
		m.rep.push(root, "", noRoot{noRootFallback})
	case fallback:
		m.rep.push(root, "", noRoot{noRootMissing})
	}
	if hasEntry {
		if work := memo.work; work != nil {
			p.Orphans = work.orphans.buf
		}
		for i, s := range p.stmts.all() {
			if s.kind == stmtValue && i != entryPos && !m.reached[i] {
				p.Orphans = append(p.Orphans, s.id)
			}
		}
	}
	p.Unresolved = m.unresolved
	if work := memo.work; work != nil {
		p.Unresolved = work.unresolved.publish(m.unresolved)
		p.Orphans = work.orphans.publish(p.Orphans)
	}
	p.Errors = m.rep.errors
	return p
}

// declarations materializes the state, Query and Mutation statements into
// p, returning the declared state defaults, which share b. As in lang-core,
// problems in a state default name the entry statement.
func (m *materializer) declarations(p *Program, b *budget) *Map {
	state := NewMap(0)
	for i, s := range p.stmts.all() {
		switch s.kind {
		case stmtState:
			key := memoKey{name: s.id, mode: asDeclaration, scope: m.rep.current}
			v, _, ok := m.recall(key)
			if !ok {
				f := m.begin(i)
				v = m.value(s.expr)
				m.finish(key, f, v, nil)
			}
			state.Set(s.id, stateDefault(v, state, m.lib, b))
		case stmtQuery:
			args := m.callArgsOf(s, i)
			q := queryInfo{id: s.id, tool: at(args, 0), args: at(args, 1), defaults: at(args, 2), refresh: at(args, 3)}
			q.deps = stateRefs(q.args)
			q.waitsFor = queryReads(q.tool, q.args)
			p.queries = append(p.queries, q)
		case stmtMutation:
			args := m.callArgsOf(s, i)
			p.mutations = append(p.mutations, mutationInfo{id: s.id, tool: at(args, 0), args: at(args, 1)})
		case stmtValue:
		}
	}
	if b.exhausted() {
		m.cutOff(tooLarge{})
	}
	return state
}

// callArgsOf materializes the args of the Query or Mutation statement s, at
// position pos, as expressions, problems naming the statement.
func (m *materializer) callArgsOf(s statement, pos int) []node {
	key := memoKey{name: s.id, mode: asDeclaration}
	if _, args, ok := m.recall(key); ok {
		return args.(listNode).items
	}
	f := m.begin(pos)
	var args []node
	m.within(s.id, func() { args = m.exprs(s.expr.(callNode).args, nil) })
	m.finish(key, f, nil, listNode{args})
	return args
}

func at(ns []node, i int) node {
	if i < len(ns) {
		return ns[i]
	}
	return nil
}

// autoDeclare declares with null every $name stmts use and do not declare
// (spec §5.1), in the order met, except a partialRef in the statement it
// ends. t holds the completed statements of stmts, whose names it keeps
// from one build of a stream to the next.
func autoDeclare(state *Map, t *stmtTable, stmts *statements, partial *partialRef) {
	declare := func(name string) {
		if _, ok := state.Get(name); !ok {
			state.Set(name, nil)
		}
	}
	declareIn := func(s statement) {
		walk(s.expr, func(n node) {
			if x, ok := n.(stateNode); ok && (partial == nil || partial.name != x.name || partial.statement != s.id) {
				declare(x.name)
			}
		})
	}
	if stmts.replaces() {
		for _, s := range stmts.all() {
			declareIn(s)
		}
		return
	}
	for _, name := range t.stateNames() {
		declare(name)
	}
	for _, s := range stmts.pending {
		declareIn(s)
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
func (m *materializer) resolvesToComponent(n node) bool {
	seen := make(map[string]bool)
	for {
		r, ok := n.(refNode)
		if !ok || seen[r.name] {
			break
		}
		seen[r.name] = true
		s, _, _ := m.lookup(r.name)
		n = s.expr
	}
	_, ok := componentCall(n)
	return ok
}

// stateDefault works out a state default once (spec §5.1), with the
// built-ins and the defaults declared above it; query results read null.
// A default calling anything but a built-in function is null, since
// library functions only exist in the client. Evaluating takes from b.
func stateDefault(v Value, declared *Map, lib *Library, b *budget) Value {
	switch v := v.(type) {
	case exprValue:
		if !onlyBuiltinFunctions(v.node, lib) {
			return nil
		}
		return newEvaluator(lib, defaultsHost{declared}, b).eval(v.node, false)
	case List:
		out := make(List, len(v))
		for i, item := range v {
			out[i] = stateDefault(item, declared, lib, b)
		}
		return out
	case *Map:
		out := NewMap(v.Len())
		for k, item := range v.All() {
			out.Set(k, stateDefault(item, declared, lib, b))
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
