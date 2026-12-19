package openuilang

import "slices"

// Materializing a program (spec §2.3, §8.2): one pass over each statement's
// syntax that resolves references (finding cycles and orphans), names
// component and call args, checks them against the library and turns
// literals into values. What only the runtime can work out ($names, query
// results, operators, built-in calls) stays an expression.
//
// This follows lang-core's parser/materialize.ts. lang-core has no limits;
// these bound what a hostile program can make the parser build, since a
// statement referenced twice by each of a chain of statements doubles at
// every link.
const (
	// maxDepth bounds how deep a materialized value may nest, references
	// followed.
	maxDepth = 200
	// maxSize bounds how many nodes one program may materialize to,
	// references followed: each use of a statement counts its full size.
	maxSize = 200_000
)

// memoMode is how a statement is materialized.
type memoMode uint8

const (
	asValue memoMode = iota
	asExpr
	// asDeclaration is a state default or the args of a Query or Mutation.
	asDeclaration
)

// memoKey names a statement materialized one way. scope is the statement
// its problems name when that is not itself: the entry, for a state
// default.
type memoKey struct {
	name  string
	mode  memoMode
	scope string
}

// memoEntry is a materialized statement, with what materializing it did
// beyond its result, so that a later build of a stream can do it again
// without materializing.
type memoEntry struct {
	value Value
	node  node
	// size is the nodes it cost, those of the statements it references
	// included; own leaves those out.
	size, own int
	// deep is how much deeper than its start it went, references followed.
	deep int
	// steps are its problems and references, in order.
	steps []memoStep
	// done reports that every statement it reached is completed, so that it
	// holds for the later builds of a stream.
	done bool
	// build is the last build that reported its problems.
	build int
}

// memoStep is problems a statement reported, or a reference it resolved.
type memoStep struct {
	problems []Problem
	ref      string
	expr     bool
}

// memoCache holds the statements a program materialized, a stream's across
// its builds. Only a stream keeps scratch space and shared child lists.
type memoCache struct {
	entries map[memoKey]*memoEntry
	build   int
	work    *streamWork
	// An unchanged list expression can grow a shared prefix of child
	// elements. Don't merge unrelated list literals with equal contents.
	listStart *node
	children  List
}

func newMemoCache() *memoCache {
	return &memoCache{entries: make(map[memoKey]*memoEntry)}
}

// recording collects a statement's memo steps while it is materialized.
type recording struct {
	steps []memoStep
	// mark is the first problem not in steps yet.
	mark int
	// refSize is the nodes its references cost.
	refSize int
	// done reports that every statement reached so far is completed.
	done bool
}

// flush adds the problems reported since the last step.
func (r *recording) flush(errors []Problem) {
	if len(errors) > r.mark {
		// A copy: the program's Errors are the caller's to change.
		r.steps = append(r.steps, memoStep{problems: slices.Clone(errors[r.mark:])})
		r.mark = len(errors)
	}
}

// materializer holds one program's materialization pass.
type materializer struct {
	stmts *statements
	// index holds the positions of the completed statements by name.
	index map[string]int
	lib   *Library
	rep   report
	// unresolved lists references that named no statement, or a statement
	// being materialized (a cycle), in the order met.
	unresolved []string
	// reached marks the statements, by position, that a reference reached:
	// the value statements left out, the entry aside, are the orphans.
	reached  []bool
	visiting map[string]bool
	// Share only one large list per build. Two independent list literals
	// in the same tree must never acquire the same identity.
	sharedList bool
	// memo materializes a statement used many times once, so it costs its
	// size once and reports its problems once; local does for those that
	// reach a pending statement, which change from build to build.
	memo  *memoCache
	local map[memoKey]*memoEntry
	// rec records the statement being materialized.
	rec   *recording
	depth int
	// reach is the greatest depth met since the statement being
	// materialized started.
	reach int
	size  int
	// cut reports that a limit stopped the pass; it is reported once.
	cut bool
}

// newMaterializer starts a build of stmts, whose completed statements index
// holds, keeping memo for the next build.
func newMaterializer(stmts *statements, index map[string]int, lib *Library, partial bool, memo *memoCache) *materializer {
	memo.build++
	var reached []bool
	var unresolved []string
	if work := memo.work; work != nil {
		work.reached = slices.Grow(work.reached[:0], stmts.len)[:stmts.len]
		clear(work.reached)
		reached, unresolved = work.reached, work.unresolved.buf
	} else {
		reached = make([]bool, stmts.len)
	}
	return &materializer{
		stmts:      stmts,
		index:      index,
		lib:        lib,
		rep:        report{lib: lib, partial: partial},
		reached:    reached,
		unresolved: unresolved,
		visiting:   make(map[string]bool),
		memo:       memo,
	}
}

// lookup returns the statement named name and its position.
func (m *materializer) lookup(name string) (statement, int, bool) {
	if j := slices.IndexFunc(m.stmts.pending, func(s statement) bool { return s.id == name }); j >= 0 {
		return m.stmts.pending[j], m.stmts.at[j], true
	}
	i, ok := m.index[name]
	if !ok {
		return statement{}, 0, false
	}
	return m.stmts.done[i], i, true
}

// dependsOn notes that the statement being recorded reaches one that is
// completed or not.
func (m *materializer) dependsOn(completed bool) {
	if m.rec != nil && !completed {
		m.rec.done = false
	}
}

func (m *materializer) cutOff(is issue) {
	if !m.cut {
		m.cut = true
		m.rep.push("", "", is)
	}
}

// enter counts cost nodes, reporting false once past the size or depth
// limit.
func (m *materializer) enter(cost int) bool {
	m.size += cost
	m.reach = max(m.reach, m.depth)
	if m.size > maxSize {
		m.cutOff(tooLarge{})
		return false
	}
	if m.depth >= maxDepth {
		m.cutOff(tooDeep{})
		return false
	}
	return true
}

// within runs f with problems naming statement id.
func (m *materializer) within(id string, f func()) {
	prev := m.rep.current
	m.rep.current = id
	f()
	m.rep.current = prev
}

// resolve materializes the statement a reference names, as an expression
// when expr is set, else as a value, and records the reference for the
// statement being materialized.
func (m *materializer) resolve(name string, expr bool) (Value, node) {
	rec := m.rec
	if rec == nil {
		return m.resolveIn(name, expr)
	}
	rec.flush(m.rep.errors)
	size := m.size
	v, n := m.resolveIn(name, expr)
	rec.steps = append(rec.steps, memoStep{ref: name, expr: expr})
	rec.refSize += m.size - size
	rec.mark = len(m.rep.errors)
	return v, n
}

// resolveIn is resolve. A reference to a Query or Mutation statement is a
// result for the runtime to read (spec §6.1).
func (m *materializer) resolveIn(name string, expr bool) (Value, node) {
	target, pos, ok := m.lookup(name)
	if !ok || m.visiting[name] {
		m.unresolved = append(m.unresolved, name)
		if expr {
			return nil, missingNode{name}
		}
		return nil, nil
	}
	m.reached[pos] = true
	if c, ok := target.expr.(callNode); ok && isReserved(c.name) {
		m.dependsOn(m.stmts.completed(pos))
		n := resultNode{name: name, mutation: c.name == "Mutation"}
		if expr {
			return nil, n
		}
		return exprValue{n}, nil
	}
	mode := asValue
	if expr {
		mode = asExpr
	}
	key := memoKey{name: name, mode: mode}
	if v, n, ok := m.recall(key); ok {
		return v, n
	}
	f := m.begin(pos)
	m.visiting[name] = true
	prev := m.rep.current
	m.rep.current = name
	var v Value
	var n node
	if expr {
		n = m.expr(target.expr, nil)
	} else {
		v = m.value(target.expr)
		if el, ok := v.(*Element); ok {
			v = withStatement(el, name)
		}
	}
	m.rep.current = prev
	delete(m.visiting, name)
	m.finish(key, f, v, n)
	return v, n
}

// recall returns the statement key names, materialized earlier in this
// build, or by an earlier one, which it does again, unless a limit could
// stop it this time.
func (m *materializer) recall(key memoKey) (Value, node, bool) {
	if e := m.local[key]; e != nil {
		v, n := m.reuse(key, e)
		return v, n, true
	}
	e := m.memo.entries[key]
	switch {
	case e == nil:
		return nil, nil, false
	case e.build == m.memo.build:
		v, n := m.reuse(key, e)
		return v, n, true
	case m.size+e.size <= maxSize && m.depth+e.deep < maxDepth:
		v, n := m.replay(e)
		return v, n, true
	}
	return nil, nil, false
}

// frame is the pass's state as a statement starts being materialized.
type frame struct {
	outer             *recording
	reach, size, miss int
}

// begin starts materializing the statement at position pos, recording
// what it does.
func (m *materializer) begin(pos int) frame {
	f := frame{outer: m.rec, reach: m.reach, size: m.size, miss: len(m.unresolved)}
	m.rec = &recording{mark: len(m.rep.errors), done: m.stmts.completed(pos)}
	m.reach = m.depth
	return f
}

// finish keeps the statement materialized as key, to v and n, since f.
func (m *materializer) finish(key memoKey, f frame, v Value, n node) {
	rec := m.rec
	rec.flush(m.rep.errors)
	e := &memoEntry{
		value: v, node: n,
		size: m.size - f.size, own: m.size - f.size - rec.refSize,
		deep:  m.reach - m.depth,
		steps: rec.steps, done: rec.done, build: m.memo.build,
	}
	m.rec, m.reach = f.outer, max(f.reach, m.reach)
	m.dependsOn(e.done)
	// A result that met a cycle or an unresolved name depends on the path
	// taken to it.
	if len(m.unresolved) == f.miss && !m.cut {
		if e.done {
			m.memo.entries[key] = e
		} else {
			if m.local == nil {
				m.local = make(map[memoKey]*memoEntry)
			}
			m.local[key] = e
		}
	}
}

// reuse returns a statement materialized earlier in this build. A reuse
// costs what the first materialization did, so shared references cannot
// grow the tree unseen.
func (m *materializer) reuse(key memoKey, e *memoEntry) (Value, node) {
	m.dependsOn(e.done)
	ok := m.enter(e.size)
	m.reach = max(m.reach, m.depth+e.deep)
	if !ok {
		if key.mode == asExpr {
			return nil, nullNode{}
		}
		return nil, nil
	}
	return e.value, e.node
}

// replay does again what materializing a completed statement did in an
// earlier build: its problems reported, its references resolved, its size
// counted. With no limit in reach, materializing it again would do the
// same.
func (m *materializer) replay(e *memoEntry) (Value, node) {
	outer := m.rec
	m.rec = nil
	for _, s := range e.steps {
		if s.problems != nil {
			m.rep.errors = append(m.rep.errors, s.problems...)
		} else {
			m.resolve(s.ref, s.expr)
		}
	}
	m.rec = outer
	m.size += e.own
	m.reach = max(m.reach, m.depth+e.deep)
	if !m.cut {
		e.build = m.memo.build
	}
	return e.value, e.node
}

// withStatement tags el with the statement it was written as. An element
// already tagged with another statement is shared, reached through an alias
// (b = a), so it is copied.
func withStatement(el *Element, id string) *Element {
	if el.Statement == "" || el.Statement == id {
		el.Statement = id
		return el
	}
	cp := *el
	cp.Statement = id
	return &cp
}

// runtimeCall reports a call the runtime evaluates: a built-in, a library
// function or action, Query or Mutation.
func (m *materializer) runtimeCall(name string) bool {
	return m.lib.call(name) != nil || isReserved(name)
}

// nameArgs pairs args with params by position; extra args are dropped.
func nameArgs(args []node, params []param) []namedArg {
	n := min(len(args), len(params))
	named := make([]namedArg, n)
	for i := range n {
		named[i] = namedArg{params[i].name, args[i]}
	}
	return named
}

// callArgs names the args of a library function or action and checks the
// literal ones (lang-core's mapCallArgs), reporting false when the call is
// invalid.
func (m *materializer) callArgs(name string, args []node, def *callDef) ([]namedArg, bool) {
	params := def.params
	if len(args) > len(params) {
		m.rep.push(name, "", excessArgs{len(params), len(args)})
	}
	named := nameArgs(args, params)
	errorsBefore := len(m.rep.errors)
	invalid := false
	for i, p := range params {
		at := -1
		if i < len(named) {
			at = i
		}
		var lit Value
		if at >= 0 {
			v, ok := literal(named[at].value)
			if !ok {
				continue
			}
			lit = v
		}
		path := "/" + p.name
		if lit == nil {
			if !p.required || p.hasDefault {
				continue
			}
			sig := signature(name, params)
			if at >= 0 {
				m.rep.push(name, path, nullRequired{sig})
			} else {
				m.rep.push(name, path, missingRequired{sig})
			}
			invalid = true
			continue
		}
		next, res := m.rep.checkValue(lit, p.schema, name, path)
		switch res {
		case checkSame:
			continue
		case checkInvalid:
			var how resolution
			next, how = resolveInvalid(p.required, p.def, p.hasDefault)
			switch how {
			case resolveParent:
				invalid = true
				continue
			case resolveOmit:
				named[at].value = nil
				continue
			case resolveDefault:
			}
		case checkChanged:
		}
		named[at].value = nodeOf(next)
	}
	// An action never runs with a value the model did not write.
	if def.kind == kindAction && len(m.rep.errors) > errorsBefore {
		invalid = true
	}
	if invalid {
		return nil, false
	}
	return dropOmitted(named), true
}

// dropOmitted removes the args callArgs left out.
func dropOmitted(named []namedArg) []namedArg {
	out := named[:0]
	for _, a := range named {
		if a.value != nil {
			out = append(out, a)
		}
	}
	return out
}

// call materializes a built-in or library call, its args by param name. An
// invalid library function call is null; an invalid action, an empty plan.
func (m *materializer) call(c callNode, scoped map[string]bool) node {
	args := m.exprs(c.args, scoped)
	def := m.lib.call(c.name)
	if def == nil || def.lazy {
		return callNode{name: c.name, args: args, fn: c.fn}
	}
	if def.builtin {
		return callNode{name: c.name, args: args, named: nameArgs(args, def.params), fn: c.fn}
	}
	if named, ok := m.callArgs(c.name, args, def); ok {
		return callNode{name: c.name, args: args, named: named, fn: c.fn}
	}
	if def.kind == kindAction {
		return callNode{name: "Action", args: []node{listNode{[]node{}}}}
	}
	return nullNode{}
}

// each materializes @Each(array, var, template) with the loop variable in
// scope inside the template (spec §3.4). It reports false when c is not a
// well-formed @Each.
func (m *materializer) each(c callNode, scoped map[string]bool) (node, bool) {
	def := m.lib.call(c.name)
	if def == nil || def.kind != kindFunction || !def.lazy || len(c.args) < 3 {
		return nil, false
	}
	name := loopVar(c.args[1])
	if name == "" {
		return nil, false
	}
	inner := make(map[string]bool, len(scoped)+1)
	for k := range scoped {
		inner[k] = true
	}
	inner[name] = true
	args := make([]node, len(c.args))
	for i, a := range c.args {
		if i == 1 {
			args[i] = a
			continue
		}
		args[i] = m.expr(a, inner)
	}
	return callNode{name: c.name, args: args, fn: c.fn}, true
}

// loopVar is @Each's variable name, written as a name or a string; "" when
// it is neither.
func loopVar(n node) string {
	switch n := n.(type) {
	case refNode:
		return n.name
	case strNode:
		return n.v
	default:
		return ""
	}
}

func (m *materializer) exprs(ns []node, scoped map[string]bool) []node {
	out := make([]node, len(ns))
	for i, n := range ns {
		out[i] = m.expr(n, scoped)
	}
	return out
}

// expr materializes n as an expression for the runtime: references
// resolved, component args named. scoped holds the @Each variables in
// scope.
func (m *materializer) expr(n node, scoped map[string]bool) node {
	if !m.enter(1) {
		return nullNode{}
	}
	m.depth++
	out := m.exprIn(n, scoped)
	m.depth--
	return out
}

func (m *materializer) exprIn(n node, scoped map[string]bool) node {
	switch n := n.(type) {
	case tooDeepNode:
		m.cutOff(tooDeep{})
		return nullNode{}
	case refNode:
		if scoped[n.name] {
			return n
		}
		v, x := m.resolve(n.name, true)
		if x == nil {
			return nodeOf(v)
		}
		return x
	case callNode:
		return m.exprCall(n, scoped)
	case listNode:
		return listNode{m.exprs(n.items, scoped)}
	case mapNode:
		entries := make([]namedArg, len(n.entries))
		for i, e := range n.entries {
			entries[i] = namedArg{e.name, m.expr(e.value, scoped)}
		}
		return mapNode{entries}
	case binNode:
		return binNode{n.op, m.expr(n.left, scoped), m.expr(n.right, scoped)}
	case notNode:
		return notNode{m.expr(n.x, scoped)}
	case negNode:
		return negNode{m.expr(n.x, scoped)}
	case condNode:
		return condNode{m.expr(n.cond, scoped), m.expr(n.then, scoped), m.expr(n.els, scoped)}
	case memberNode:
		return memberNode{m.expr(n.x, scoped), n.field}
	case indexNode:
		return indexNode{m.expr(n.x, scoped), m.expr(n.index, scoped)}
	case assignNode:
		return assignNode{n.name, m.expr(n.x, scoped)}
	default:
		// Literals, $names, results and placeholders stay as they are.
		return n
	}
}

func (m *materializer) exprCall(c callNode, scoped map[string]bool) node {
	if c.fn && !m.runtimeCall(c.name) {
		m.rep.push(c.name, "", unknownFunction{})
		return nullNode{}
	}
	if each, ok := m.each(c, scoped); ok {
		return each
	}
	if m.runtimeCall(c.name) {
		return m.call(c, scoped)
	}
	args := m.exprs(c.args, scoped)
	def := m.lib.component(c.name)
	if def == nil {
		m.rep.push(c.name, "", unknownComponent{})
		return callNode{name: c.name, args: args, fn: c.fn}
	}
	return callNode{name: c.name, args: args, named: nameArgs(args, def.params), fn: c.fn}
}

// value materializes n as a value: components built and checked, literals
// plain, the rest kept as expressions for the runtime.
func (m *materializer) value(n node) Value {
	if !m.enter(1) {
		return nil
	}
	m.depth++
	out := m.valueIn(n)
	m.depth--
	return out
}

func (m *materializer) valueIn(n node) Value {
	switch n := n.(type) {
	case tooDeepNode:
		m.cutOff(tooDeep{})
		return nil
	case refNode:
		v, x := m.resolve(n.name, false)
		if x != nil {
			return exprValue{x}
		}
		return v
	case strNode:
		return String(n.v)
	case numNode:
		return Number(n.v)
	case boolNode:
		return Bool(n.v)
	case nullNode, missingNode:
		return nil
	case litNode:
		return n.v
	case listNode:
		return m.list(n)
	case mapNode:
		out := NewMap(len(n.entries))
		for _, e := range n.entries {
			out.Set(e.name, m.value(e.value))
		}
		return out
	case callNode:
		return m.component(n)
	default:
		return exprValue{m.expr(n, nil)}
	}
}

// list materializes a list. A component that was dropped and a reference
// that did not resolve leave no hole.
func (m *materializer) list(n listNode) Value {
	// Resolve into scratch first: a large list of forward references may
	// have only a handful of visible children.
	work := m.memo.work
	if work == nil || m.sharedList || len(n.items) < shareListAt {
		return m.listInto(make(List, 0, len(n.items)), n)
	}
	m.sharedList = true
	items := m.listInto(work.children, n)
	if len(items) == 0 {
		return List{}
	}
	last := m.memo.children
	if m.memo.listStart == &n.items[0] && len(items) >= len(last) && slices.EqualFunc(items[:len(last)], last, sameValue) {
		// Only extend beyond the end seen by any previous reader.
		last = append(last, items[len(last):]...)
	} else {
		last = slices.Clone(items)
	}
	clear(items)
	work.children = items[:0]
	m.memo.listStart, m.memo.children = &n.items[0], last
	return slices.Clip(last)
}

func (m *materializer) listInto(out List, n listNode) List {
	for _, item := range n.items {
		if _, ok := item.(missingNode); ok {
			continue
		}
		v := m.value(item)
		if v == nil {
			switch item.(type) {
			case callNode, refNode:
				continue
			default:
				// Any other null is a value the list holds.
			}
		}
		out = append(out, v)
	}
	return out
}

// component materializes a call written as a value: a component checked
// against its params (spec §8.2) or dropped as null, or a runtime call kept
// as an expression.
func (m *materializer) component(c callNode) Value {
	if c.fn && !m.runtimeCall(c.name) {
		m.rep.push(c.name, "", unknownFunction{})
		return nil
	}
	if isReserved(c.name) {
		m.rep.push(c.name, "", inlineReserved{})
		return nil
	}
	if m.runtimeCall(c.name) {
		if each, ok := m.each(c, nil); ok {
			return exprValue{each}
		}
		return exprValue{m.call(c, nil)}
	}
	def := m.lib.component(c.name)
	if def == nil {
		m.rep.push(c.name, "", unknownComponent{})
		return nil
	}
	props := NewMap(len(def.params))
	drop := false
	for i, p := range def.params[:min(len(def.params), len(c.args))] {
		v := m.value(c.args[i])
		props.Set(p.name, v)
		next, res := m.rep.checkValue(v, p.schema, c.name, "/"+p.name)
		switch res {
		case checkSame:
		case checkChanged:
			props.Set(p.name, next)
		case checkInvalid:
			switch fill, how := resolveInvalid(p.required, p.def, p.hasDefault); how {
			case resolveParent:
				drop = true
			case resolveOmit:
				props.Delete(p.name)
			case resolveDefault:
				props.Set(p.name, fill)
			}
		}
	}
	if len(c.args) > len(def.params) {
		m.rep.push(c.name, "", excessArgs{len(def.params), len(c.args)})
	}
	if !m.fillRequired(c.name, def.params, props) || drop {
		return nil
	}
	dyn := false
	for _, v := range props.All() {
		if dynamic(v) {
			dyn = true
			break
		}
	}
	return &Element{Name: c.name, Props: props, Partial: m.rep.partial, dynamic: dyn}
}

// fillRequired gives each required prop that is absent or null its schema
// default, reporting the ones without (spec §8.2). It reports false when
// any was missing.
func (m *materializer) fillRequired(name string, params []param, props *Map) bool {
	ok := true
	var sig string
	for _, p := range params {
		v, has := props.Get(p.name)
		if !p.required || v != nil {
			continue
		}
		if p.hasDefault {
			props.Set(p.name, p.def)
			continue
		}
		if sig == "" {
			sig = signature(name, params)
		}
		if has {
			m.rep.push(name, "/"+p.name, nullRequired{sig})
		} else {
			m.rep.push(name, "/"+p.name, missingRequired{sig})
		}
		ok = false
	}
	return ok
}

// dynamic reports whether v still needs evaluating. An object with a steps
// list counts, as in lang-core, so that data cannot pose as an action plan.
func dynamic(v Value) bool {
	switch v := v.(type) {
	case exprValue:
		return true
	case List:
		for _, item := range v {
			if dynamic(item) {
				return true
			}
		}
	case *Element:
		return v.dynamic
	case *Map:
		if steps, _ := v.Get("steps"); steps != nil {
			if _, ok := steps.(List); ok {
				return true
			}
		}
		for _, item := range v.All() {
			if dynamic(item) {
				return true
			}
		}
	}
	return false
}
