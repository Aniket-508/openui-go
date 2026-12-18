package openuilang

import "math"

// Evaluation (spec §3, §6.3): expressions to values, action calls to plans,
// and a materialized tree to one of plain props ready to draw. This follows
// lang-core's runtime/evaluator.ts, evaluate-prop.ts and evaluate-tree.ts.

// host is what the evaluator reads from the page it runs in.
type host interface {
	// state returns a $name's value, nil when unset.
	state(name string) Value
	// result returns a query's or mutation's result by statement name.
	result(name string) Value
	// function runs one of the library's own functions on its checked args.
	function(name string, args *Map) (Value, error)
}

// maxSteps bounds the steps one evaluator may take: an @Each over an @Each
// multiplies fast. Past it, what is left evaluates to null and a too-large
// problem is reported once. lang-core has no limit.
const maxSteps = 1_000_000

// evalSite is the element prop being worked out, which runtime problems
// name.
type evalSite struct {
	component, statement, prop string
}

// evaluator evaluates against a library and a host. It is used for one
// evaluation and then dropped.
type evaluator struct {
	lib   *Library
	host  host
	steps int
	// site is set while an element's props are worked out. As in lang-core,
	// a runtime problem is reported only there; elsewhere (state defaults,
	// action values, a runtime-picked entry) it is silent.
	site     *evalSite
	problems []Problem
}

// report reports a runtime problem at the current site (spec §8.2).
func (e *evaluator) report(message string) {
	if e.site == nil {
		return
	}
	e.problems = append(e.problems, Problem{
		Source:      SourceRuntime,
		Code:        "runtime-error",
		StatementID: e.site.statement,
		Component:   e.site.component,
		Message:     `Evaluating prop "` + e.site.prop + `" on ` + e.site.component + " failed: " + message,
		Hint:        `Check the expression used for prop "` + e.site.prop + `"`,
	})
}

// step counts a step, reporting false once past maxSteps.
func (e *evaluator) step() bool {
	e.steps++
	if e.steps == maxSteps+1 {
		e.problems = append(e.problems, Problem{
			Source:  SourceRuntime,
			Code:    "too-large",
			Message: "The page took too long to work out; the rest is left out",
			Hint:    "Use smaller lists, and fewer nested @Each",
		})
	}
	return e.steps <= maxSteps
}

// eval returns n's value. With schema set, components are worked out as
// the tree's are: bindable props bound, other $names read.
func (e *evaluator) eval(n node, schema bool) Value {
	if !e.step() {
		return nil
	}
	switch n := n.(type) {
	case strNode:
		return String(n.v)
	case numNode:
		return Number(n.v)
	case boolNode:
		return Bool(n.v)
	case litNode:
		return fresh(n.v)
	case stateNode:
		return e.host.state(n.name)
	case refNode:
		return e.host.result(n.name)
	case resultNode:
		return e.host.result(n.name)
	case listNode:
		out := make(List, len(n.items))
		for i, item := range n.items {
			out[i] = e.eval(item, false)
		}
		return out
	case mapNode:
		out := NewMap(len(n.entries))
		for _, en := range n.entries {
			out.Set(en.name, e.eval(en.value, false))
		}
		return out
	case callNode:
		return e.call(n, schema)
	case binNode:
		return e.binary(n)
	case notNode:
		return Bool(!truthy(e.eval(n.x, false)))
	case negNode:
		return Number(-toNumber(e.eval(n.x, false)))
	case condNode:
		if truthy(e.eval(n.cond, false)) {
			return e.eval(n.then, false)
		}
		return e.eval(n.els, false)
	case memberNode:
		return member(e.eval(n.x, false), n.field)
	case indexNode:
		return index(e.eval(n.x, false), e.eval(n.index, false))
	case assignNode:
		return Binding(n.name)
	default:
		// null, an unresolved reference, nesting cut off.
		return nil
	}
}

// fresh is a value put in place as a literal, evaluated: a component or a
// plan comes out as a new object each time, as the literal lang-core puts
// in place does, so it is the same object as nothing else (sameObject).
// Lists and objects are never put in place as values (nodeOf).
func fresh(v Value) Value {
	switch v := v.(type) {
	case *Element:
		out := *v
		return &out
	case *Plan:
		out := *v
		return &out
	}
	return v
}

// binary evaluates an operator as lang-core does (spec §3.2): && and ||
// short-circuit and return an operand, + joins when either side is a
// string, and dividing by zero gives 0.
func (e *evaluator) binary(n binNode) Value {
	l := e.eval(n.left, false)
	switch n.op {
	case opAnd:
		if !truthy(l) {
			return l
		}
		return e.eval(n.right, false)
	case opOr:
		if truthy(l) {
			return l
		}
		return e.eval(n.right, false)
	default:
		// The other operators read both sides.
	}
	r := e.eval(n.right, false)
	switch n.op {
	case opAdd:
		_, ls := l.(String)
		_, rs := r.(String)
		if ls || rs {
			return String(text(l) + text(r))
		}
		return Number(toNumber(l) + toNumber(r))
	case opSub:
		return Number(toNumber(l) - toNumber(r))
	case opMul:
		return Number(toNumber(l) * toNumber(r))
	case opDiv:
		if toNumber(r) == 0 {
			return Number(0)
		}
		return Number(toNumber(l) / toNumber(r))
	case opRem:
		if toNumber(r) == 0 {
			return Number(0)
		}
		return Number(math.Mod(toNumber(l), toNumber(r)))
	case opEq:
		return Bool(looseEqual(l, r))
	case opNe:
		return Bool(!looseEqual(l, r))
	case opGt:
		return Bool(toNumber(l) > toNumber(r))
	case opLt:
		return Bool(toNumber(l) < toNumber(r))
	case opGe:
		return Bool(toNumber(l) >= toNumber(r))
	default:
		return Bool(toNumber(l) <= toNumber(r))
	}
}

// text is String(v ?? ""), so a null operand of + joins as nothing.
func text(v Value) string {
	if v == nil {
		return ""
	}
	return toString(v)
}

// member is x.field (spec §3.3). On a list it plucks the field from every
// element, except length. A component reads as an object without fields.
func member(x Value, field string) Value {
	switch x := x.(type) {
	case List:
		if field == "length" {
			return Number(len(x))
		}
		out := make(List, len(x))
		for i, item := range x {
			out[i] = property(item, field)
		}
		return out
	case *Element:
		return nil
	}
	return property(x, field)
}

// index is x[i]: a list by a whole number, anything else by i as a string.
func index(x, i Value) Value {
	if x == nil || i == nil {
		return nil
	}
	switch x := x.(type) {
	case List:
		n := toNumber(i)
		if n >= 0 && n < float64(len(x)) && n == math.Trunc(n) {
			return x[int(n)]
		}
		return nil
	case *Element:
		return nil
	}
	return property(x, toString(i))
}

// args evaluates a built-in's args by param name.
func (e *evaluator) args(c callNode, params []param) *Map {
	named := c.named
	if named == nil {
		named = nameArgs(c.args, params)
	}
	out := NewMap(len(named))
	for _, a := range named {
		out.Set(a.name, e.eval(a.value, false))
	}
	return out
}

// call evaluates a call: a built-in function, an action (to a plan), a
// library function, or a component the parser named the args of.
func (e *evaluator) call(c callNode, schema bool) Value {
	if def := e.lib.call(c.name); def != nil && def.builtin {
		switch {
		case def.kind == kindAction:
			return e.action(c, def)
		case def.lazy:
			return e.each(c.args, schema)
		}
		v, _ := callBuiltin(c.name, e.args(c, def.params))
		return v
	}
	if def := e.lib.function(c.name); def != nil {
		return e.callFunction(c, def)
	}
	if def := e.lib.action(c.name); def != nil {
		return e.customAction(c, def)
	}
	if c.named != nil {
		return e.component(c, schema)
	}
	return nil
}

// libraryArgs evaluates a library call's args by name. An explicit null for
// an optional param is left out, so its default applies. It reports false
// when a required one is null with no default: the call is skipped
// silently, since a $name may simply be unset yet.
func (e *evaluator) libraryArgs(c callNode, schema Value) (*Map, bool) {
	s := asMap(schema)
	props := mapField(s, "properties")
	required, _ := mapValue(s, "required").(List)
	named := c.named
	if named == nil {
		named = make([]namedArg, 0, min(props.Len(), len(c.args)))
		for i, k := range props.Keys()[:min(props.Len(), len(c.args))] {
			named = append(named, namedArg{k, c.args[i]})
		}
	}
	out := NewMap(len(named))
	for _, a := range named {
		v := e.eval(a.value, false)
		if v == nil && !hasString(required, a.name) {
			continue
		}
		out.Set(a.name, v)
	}
	for _, k := range required {
		key, ok := k.(String)
		if !ok {
			continue
		}
		if v, _ := out.Get(string(key)); v != nil {
			continue
		}
		if _, ok := defaultOf(mapValue(props, string(key))); !ok {
			return nil, false
		}
	}
	return out, true
}

// check checks a library call's value against its schema, reporting each
// problem. It reports false when the value is invalid, or, when strict,
// when anything was reported.
func (e *evaluator) check(v, schema Value, name, path string, strict bool) (Value, bool) {
	r := report{lib: e.lib}
	out, res := r.checkValue(v, schema, name, path)
	for i := range r.errors {
		e.report("@" + name + ": " + r.errors[i].Message)
	}
	if res == checkInvalid || strict && len(r.errors) > 0 {
		return nil, false
	}
	return out, true
}

// callFunction runs a library function through the host, its args and
// result checked against the library's schemas (prompt.md §3.1).
func (e *evaluator) callFunction(c callNode, def *callDef) Value {
	raw, ok := e.libraryArgs(c, def.paramsSchema)
	if !ok {
		return nil
	}
	checked, ok := e.check(raw, def.paramsSchema, c.name, "", false)
	if !ok {
		return nil
	}
	args, _ := checked.(*Map)
	result, err := e.host.function(c.name, args)
	if err != nil {
		e.report("@" + c.name + " threw: " + err.Error())
		return nil
	}
	out, _ := e.check(result, def.returns, c.name, "/returns", false)
	return out
}

// customAction is a library action as a one-step plan. Any invalid arg,
// even an optional one with a default, gives an empty plan: an action never
// runs with a value the model did not write.
func (e *evaluator) customAction(c callNode, def *callDef) *Plan {
	raw, ok := e.libraryArgs(c, def.paramsSchema)
	if !ok {
		return &Plan{}
	}
	checked, ok := e.check(raw, def.paramsSchema, c.name, "", true)
	params, isMap := checked.(*Map)
	if !ok || !isMap {
		return &Plan{}
	}
	return &Plan{steps: []step{customStep{name: c.name, params: params}}}
}

// action is a built-in action as a one-step plan, an invalid one as an
// empty plan, and Action([…]) as its plans flattened (spec §6.3).
func (e *evaluator) action(c callNode, def *callDef) *Plan {
	var s step
	switch c.name {
	case "Action":
		return e.actionList(c.args)
	case "ToAssistant":
		args := e.args(c, def.params)
		message, _ := args.Get("message")
		context, _ := args.Get("context")
		s = toAssistantStep{message: text(message), context: context, hasContext: context != nil}
	case "OpenUrl":
		url, _ := e.args(c, def.params).Get("url")
		s = openURLStep{text(url)}
	case "Run":
		r, ok := at(c.args, 0).(resultNode)
		if !ok {
			return &Plan{}
		}
		s = runStep{statement: r.name, mutation: r.mutation}
	case "Set":
		target, ok := at(c.args, 0).(stateNode)
		if !ok || len(c.args) < 2 {
			return &Plan{}
		}
		s = setStep{target: target.name, value: c.args[1]}
	case "Reset":
		var targets []string
		for _, a := range c.args {
			if t, ok := a.(stateNode); ok {
				targets = append(targets, t.name)
			}
		}
		if len(targets) == 0 {
			return &Plan{}
		}
		s = resetStep{targets}
	default:
		return &Plan{}
	}
	return &Plan{steps: []step{s}}
}

// actionList flattens the plans of Action([…]); anything else in the list
// is dropped.
func (e *evaluator) actionList(args []node) *Plan {
	if len(args) == 0 {
		return &Plan{}
	}
	items, _ := e.eval(args[0], false).(List)
	var steps []step
	for _, item := range items {
		if p, ok := item.(*Plan); ok {
			steps = append(steps, p.steps...)
		}
	}
	return &Plan{steps: steps}
}

// component builds a component an expression calls. With schema set, its
// bindable props bind their $name, other $names are read, and the
// components in its props are worked out in place.
func (e *evaluator) component(c callNode, schema bool) *Element {
	comp := e.lib.component(c.name)
	props := NewMap(len(c.named))
	for _, a := range c.named {
		s, isState := a.value.(stateNode)
		switch {
		case !isState:
			props.Set(a.name, e.eval(a.value, schema))
		case !schema:
			props.Set(a.name, exprValue{s})
		case bindable(comp, a.name):
			props.Set(a.name, Binding(s.name))
		default:
			props.Set(a.name, e.host.state(s.name))
		}
	}
	if schema {
		for _, k := range props.Keys() {
			v, _ := props.Get(k)
			switch v := v.(type) {
			case *Element:
				props.Set(k, e.inline(v))
			case List:
				props.Set(k, mapElements(v, e.inline))
			}
		}
	}
	return &Element{Name: c.name, Props: props, dynamic: true}
}

// bindable reports a component prop that binds a $name two-way (spec §5.2).
func bindable(comp *component, prop string) bool {
	if comp == nil {
		return false
	}
	for _, p := range comp.params {
		if p.name == prop {
			return p.bindable
		}
	}
	return false
}

// mapElements returns items with f applied to its elements, sharing items
// when it has none.
func mapElements(items List, f func(*Element) *Element) List {
	var out List
	for i, item := range items {
		el, ok := item.(*Element)
		if !ok {
			continue
		}
		if out == nil {
			out = make(List, len(items))
			copy(out, items)
		}
		out[i] = f(el)
	}
	if out == nil {
		return items
	}
	return out
}

// each is @Each(array, var, template) (spec §3.4): the template once per
// element, the loop variable replaced by the element first, so an action
// in it keeps its own element when it runs later.
func (e *evaluator) each(args []node, schema bool) List {
	if len(args) < 3 {
		return List{}
	}
	items, ok := e.eval(args[0], false).(List)
	name := loopVar(args[1])
	if !ok || name == "" {
		return List{}
	}
	out := make(List, len(items))
	for i, item := range items {
		r := e.eval(e.substitute(args[2], name, item), schema)
		if el, ok := r.(*Element); ok && schema {
			r = e.inline(el)
		}
		out[i] = r
	}
	return out
}

// substitute returns n with references to name replaced by v. x.f on a
// replaced object literal reads the field at once, as lang-core's
// substituteRef does.
func (e *evaluator) substitute(n node, name string, v Value) node {
	sub := func(x node) node { return e.substitute(x, name, v) }
	switch n := n.(type) {
	case refNode:
		if n.name == name {
			return nodeOf(v)
		}
		return n
	case memberNode:
		x := sub(n.x)
		if m, ok := x.(mapNode); ok {
			for _, en := range m.entries {
				if en.name == n.field {
					return en.value
				}
			}
		}
		return memberNode{x, n.field}
	case indexNode:
		return indexNode{sub(n.x), sub(n.index)}
	case binNode:
		return binNode{n.op, sub(n.left), sub(n.right)}
	case notNode:
		return notNode{sub(n.x)}
	case negNode:
		return negNode{sub(n.x)}
	case condNode:
		return condNode{sub(n.cond), sub(n.then), sub(n.els)}
	case listNode:
		items := make([]node, len(n.items))
		for i, item := range n.items {
			items[i] = sub(item)
		}
		return listNode{items}
	case mapNode:
		entries := make([]namedArg, len(n.entries))
		for i, en := range n.entries {
			entries[i] = namedArg{en.name, sub(en.value)}
		}
		return mapNode{entries}
	case callNode:
		args := make([]node, len(n.args))
		for i, a := range n.args {
			args[i] = sub(a)
		}
		return callNode{name: n.name, args: args, named: e.substituteNamed(n, args, sub), fn: n.fn}
	case assignNode:
		return assignNode{n.name, sub(n.x)}
	default:
		// Literals, $names, results and placeholders hold no reference.
		return n
	}
}

// substituteNamed substitutes a call's named args. Each one is its arg at
// the param's position, or a literal the parser put in its place, so it is
// taken from the substituted args rather than substituted again: that
// would double the work at every level of nesting.
func (e *evaluator) substituteNamed(c callNode, args []node, sub func(node) node) []namedArg {
	if c.named == nil {
		return nil
	}
	params := e.paramsOf(c.name)
	out := make([]namedArg, len(c.named))
	for i, a := range c.named {
		j := paramIndex(params, a.name)
		switch {
		case isLiteral(a.value):
			out[i] = a
		case j >= 0 && j < len(args):
			out[i] = namedArg{a.name, args[j]}
		default:
			out[i] = namedArg{a.name, sub(a.value)}
		}
	}
	return out
}

// paramsOf returns the params of a component or call.
func (e *evaluator) paramsOf(name string) []param {
	if comp := e.lib.component(name); comp != nil {
		return comp.params
	}
	if def := e.lib.call(name); def != nil {
		return def.params
	}
	return nil
}

func paramIndex(params []param, name string) int {
	for i, p := range params {
		if p.name == name {
			return i
		}
	}
	return -1
}

// isLiteral reports a node no substitution changes: a literal, or a value
// already put in place.
func isLiteral(n node) bool {
	switch n := n.(type) {
	case strNode, numNode, boolNode, nullNode, litNode:
		return true
	case listNode:
		for _, item := range n.items {
			if !isLiteral(item) {
				return false
			}
		}
		return true
	case mapNode:
		for _, en := range n.entries {
			if !isLiteral(en.value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// evaluateElement works out el's props for drawing (spec §3, §5.2):
// bindable props keep their binding, everything else becomes a plain value.
// Runtime problems name el and the prop.
func (e *evaluator) evaluateElement(el *Element) *Element {
	return e.element(el, true)
}

// inline works out the props of a component an expression made. Its
// runtime problems name the prop being worked out, as lang-core's do.
func (e *evaluator) inline(el *Element) *Element {
	return e.element(el, false)
}

func (e *evaluator) element(el *Element, site bool) *Element {
	if !el.dynamic || !e.step() {
		return el
	}
	comp := e.lib.component(el.Name)
	rec := e.inline
	var s evalSite
	if site {
		rec = e.evaluateElement
		prev := e.site
		s = evalSite{component: el.Name, statement: el.Statement}
		e.site = &s
		defer func() { e.site = prev }()
	}
	props := NewMap(el.Props.Len())
	for k, v := range el.Props.All() {
		s.prop = k
		props.Set(k, e.prop(v, bindable(comp, k), rec))
	}
	out := *el
	out.Props = props
	// Its props are values now: working them out again changes nothing.
	out.dynamic = false
	return &out
}

// prop works out one prop value; rec works out the components in it.
func (e *evaluator) prop(v Value, bindable bool, rec func(*Element) *Element) Value {
	switch v := v.(type) {
	case Binding:
		if bindable {
			return v
		}
		return e.host.state(string(v))
	case exprValue:
		if s, ok := v.node.(stateNode); ok && bindable {
			return Binding(s.name)
		}
		switch r := e.eval(v.node, true).(type) {
		case *Element:
			return rec(r)
		case List:
			return mapElements(r, rec)
		case Binding:
			if !bindable {
				return e.host.state(string(r))
			}
			return r
		default:
			return r
		}
	case List:
		out := make(List, len(v))
		for i, item := range v {
			out[i] = e.prop(item, bindable, rec)
		}
		return out
	case *Element:
		return rec(v)
	case *Map:
		return e.propObject(v, bindable, rec)
	}
	return v
}

// propObject works out an object prop's values when any is an object.
func (e *evaluator) propObject(m *Map, bindable bool, rec func(*Element) *Element) Value {
	nested := false
	for _, v := range m.All() {
		if isObject(v) {
			nested = true
			break
		}
	}
	if !nested {
		return m
	}
	out := NewMap(m.Len())
	for k, v := range m.All() {
		out.Set(k, e.prop(v, bindable, rec))
	}
	return out
}

// evaluateRoot works out the entry's tree: the root, or the component a
// runtime-picked entry gives. It is nil when nothing renders.
func (e *evaluator) evaluateRoot(p *Program) *Element {
	if p.Root != nil {
		return e.evaluateElement(p.Root)
	}
	if p.rootExpr == nil {
		return nil
	}
	if el, ok := e.eval(p.rootExpr, true).(*Element); ok {
		return e.evaluateElement(el)
	}
	e.problems = append(e.problems, Problem{
		Source:      SourceRuntime,
		Code:        "no-root",
		StatementID: "root",
		Message:     "root does not evaluate to a component",
	})
	return nil
}
