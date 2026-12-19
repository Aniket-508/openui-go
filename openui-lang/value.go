package openuilang

import (
	"cmp"
	"iter"
	"slices"
	"strconv"
)

// Value is an OpenUI Lang value (spec §3.1). A nil Value is null.
//
// The concrete types are [Bool], [Number], [String], [List], *[Map],
// *[Element], *[Plan] and [Binding]. Evaluated trees hold no other kinds.
type Value interface {
	isValue()
}

// Bool is a boolean value.
type Bool bool

// Number is a number value. Like a JavaScript number it is a float64.
type Number float64

// String is a string value.
type String string

// List is an array value.
type List []Value

// Binding is a two-way binding of a bindable prop to a state variable such as
// "$query" (spec §5.2). Renderers show the variable's value and write edits
// back through the runtime.
type Binding string

func (Bool) isValue()     {}
func (Number) isValue()   {}
func (String) isValue()   {}
func (List) isValue()     {}
func (*Map) isValue()     {}
func (*Element) isValue() {}
func (*Plan) isValue()    {}
func (Binding) isValue()  {}

// exprValue is an expression the runtime still has to work out: a $name, a
// query result or a built-in call. It only appears in a parsed tree, before
// evaluation, and never in what [Runtime] hands to a renderer.
type exprValue struct{ node node }

func (exprValue) isValue() {}

// Map is an object value. Its keys are in JavaScript's own-property order:
// array indices ("2", "10") first in numeric order, then the other keys in
// insertion order. JSON.parse and object literals build objects this way, so
// events and state serialize as lang-core's do. A nil *Map is an empty object
// for reading.
type Map struct {
	keys []string
	vals map[string]Value
	// indices counts the array-index keys at the front of keys.
	indices int
}

// NewMap returns an empty object with room for n keys.
func NewMap(n int) *Map {
	return &Map{keys: make([]string, 0, n), vals: make(map[string]Value, n)}
}

// Len returns the number of keys.
func (m *Map) Len() int {
	if m == nil {
		return 0
	}
	return len(m.keys)
}

// Get returns the value of key and whether it is present.
func (m *Map) Get(key string) (Value, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m.vals[key]
	return v, ok
}

// Set sets key to v. An existing key keeps its position; a new one goes last,
// or among the array indices at the front when it is one.
func (m *Map) Set(key string, v Value) {
	if m.vals == nil {
		m.vals = make(map[string]Value)
	}
	if _, ok := m.vals[key]; !ok {
		if n, ok := arrayIndex(key); ok {
			at, _ := slices.BinarySearchFunc(m.keys[:m.indices], n, func(k string, n uint32) int {
				i, _ := arrayIndex(k)
				return cmp.Compare(i, n)
			})
			m.keys = slices.Insert(m.keys, at, key)
			m.indices++
		} else {
			m.keys = append(m.keys, key)
		}
	}
	m.vals[key] = v
}

// add sets key to v as Set does, except that a new array index goes last:
// call order once all keys are added. Building an object of n index keys
// this way takes n log n, where Set, keeping the indices in order on every
// insert, takes n² for keys written in descending order.
func (m *Map) add(key string, v Value) {
	if _, ok := m.vals[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.vals[key] = v
}

// order puts the keys added with add in own-property order: the array
// indices first in numeric order, then the others as added.
func (m *Map) order() {
	slices.SortStableFunc(m.keys, func(a, b string) int {
		i, aIndex := arrayIndex(a)
		j, bIndex := arrayIndex(b)
		switch {
		case aIndex && bIndex:
			return cmp.Compare(i, j)
		case aIndex:
			return -1
		case bIndex:
			return 1
		}
		return 0
	})
	m.indices = 0
	for _, k := range m.keys {
		if _, ok := arrayIndex(k); !ok {
			break
		}
		m.indices++
	}
}

// arrayIndex reports whether k is an ECMAScript array index: the canonical
// decimal form of an integer below 2^32-1.
func arrayIndex(k string) (uint32, bool) {
	// Most property names are identifiers. Avoid allocating a ParseUint
	// error for every component prop on every stream update.
	if k == "" || !isDigit(k[0]) || len(k) > 10 || len(k) > 1 && k[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(k, 10, 32)
	if err != nil || n == 1<<32-1 {
		return 0, false
	}
	return uint32(n), true
}

// Delete removes key, keeping the order of the others.
func (m *Map) Delete(key string) {
	if m == nil {
		return
	}
	if _, ok := m.vals[key]; !ok {
		return
	}
	delete(m.vals, key)
	if _, ok := arrayIndex(key); ok {
		m.indices--
	}
	m.keys = slices.DeleteFunc(m.keys, func(k string) bool { return k == key })
}

// Keys returns the keys in order. The caller must not modify the slice.
func (m *Map) Keys() []string {
	if m == nil {
		return nil
	}
	return m.keys
}

// All iterates over the entries in order.
func (m *Map) All() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		if m == nil {
			return
		}
		for _, k := range m.keys {
			if !yield(k, m.vals[k]) {
				return
			}
		}
	}
}

// Clone returns a shallow copy: the entries are shared.
func (m *Map) Clone() *Map {
	out := NewMap(m.Len())
	for k, v := range m.All() {
		out.Set(k, v)
	}
	return out
}

// copyValue returns a deep copy of v: its lists, objects and components
// are new, and its plans, which nothing outside the package can modify,
// are shared.
func copyValue(v Value) Value {
	var c copier
	return c.copy(v)
}

// copier deep-copies values, copying a list, object or component held in
// several places once: the copy holds it the same way (sameObject), and a
// value holding the same list many times over copies in the time of its
// distinct parts. One copier makes one copy of several values that may
// share parts.
type copier struct {
	seen map[any]Value
}

// listID is a list's identity (sameObject): its backing array and length.
type listID struct {
	first *Value
	n     int
}

func (c *copier) copy(v Value) Value {
	var key any
	switch v := v.(type) {
	case List:
		if v == nil {
			return List(nil)
		}
		if len(v) == 0 {
			return List{}
		}
		key = listID{&v[0], len(v)}
	case *Map:
		if v == nil {
			return (*Map)(nil)
		}
		key = v
	case *Element:
		if v == nil {
			return (*Element)(nil)
		}
		key = v
	default:
		return v
	}
	if out, ok := c.seen[key]; ok {
		return out
	}
	if c.seen == nil {
		c.seen = make(map[any]Value)
	}
	switch v := v.(type) {
	case List:
		out := make(List, len(v))
		c.seen[key] = out
		for i, item := range v {
			out[i] = c.copy(item)
		}
		return out
	case *Map:
		out := &Map{keys: slices.Clone(v.keys), vals: make(map[string]Value, len(v.vals)), indices: v.indices}
		c.seen[key] = out
		for k, item := range v.vals {
			out.vals[k] = c.copy(item)
		}
		return out
	default:
		el := v.(*Element)
		out := *el
		c.seen[key] = &out
		out.Props, _ = c.copy(el.Props).(*Map)
		return &out
	}
}

// Element is a component instance: its type and named props.
type Element struct {
	// Name is the component name, such as "Card".
	Name string
	// Props holds the props by name, in the component's positional order.
	Props *Map
	// Statement is the statement the element was written as, or "" for an
	// inline component. Renderers key widget state by it.
	Statement string
	// Partial reports that the element was parsed from text that needed
	// implicit closing: the stream has not delivered all of it yet.
	Partial bool

	// dynamic reports that some prop still needs evaluating.
	dynamic bool
}

// Prop returns the prop named name, or nil.
func (e *Element) Prop(name string) Value {
	v, _ := e.Props.Get(name)
	return v
}

// Plan is what an action prop holds: the steps a click runs, in order
// (spec §6.3). Hand it to [Runtime.Act].
type Plan struct {
	steps []step
}

// Len returns the number of actions in the plan.
func (p *Plan) Len() int {
	if p == nil {
		return 0
	}
	return len(p.steps)
}

// step is one action of a plan.
//
//sumtype:decl
type step interface{ isStep() }

// runStep is @Run(ref): run a mutation, or fetch a query again.
type runStep struct {
	statement string
	mutation  bool
}

// toAssistantStep is @ToAssistant(message, context?).
type toAssistantStep struct {
	message    string
	context    Value
	hasContext bool
}

// openURLStep is @OpenUrl(url).
type openURLStep struct{ url string }

// setStep is @Set($name, value). The value is worked out when the action runs.
type setStep struct {
	target string
	value  node
}

// resetStep is @Reset($a, $b, ...).
type resetStep struct{ targets []string }

// customStep is a library action @Name(args), its params by name.
type customStep struct {
	name   string
	params *Map
}

func (runStep) isStep()         {}
func (toAssistantStep) isStep() {}
func (openURLStep) isStep()     {}
func (setStep) isStep()         {}
func (resetStep) isStep()       {}
func (customStep) isStep()      {}

// isObject reports JavaScript's typeof v === "object" for a non-null value:
// lists, objects, components, plans, bindings and unevaluated expressions.
func isObject(v Value) bool {
	switch v.(type) {
	case List, *Map, *Element, *Plan, Binding, exprValue:
		return true
	}
	return false
}

// Equal reports whether a and b are the same value: the same kind and, for
// lists, objects and elements, equal contents. Object key order is ignored.
func Equal(a, b Value) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case Bool:
		b, ok := b.(Bool)
		return ok && a == b
	case Number:
		b, ok := b.(Number)
		return ok && a == b
	case String:
		b, ok := b.(String)
		return ok && a == b
	case Binding:
		b, ok := b.(Binding)
		return ok && a == b
	case List:
		b, ok := b.(List)
		return ok && slices.EqualFunc(a, b, Equal)
	case *Map:
		b, ok := b.(*Map)
		return ok && mapsEqual(a, b)
	case *Element:
		b, ok := b.(*Element)
		return ok && (a == b || a.Name == b.Name && a.Statement == b.Statement &&
			a.Partial == b.Partial && mapsEqual(a.Props, b.Props))
	case *Plan:
		b, ok := b.(*Plan)
		return ok && (a == b || slices.EqualFunc(a.steps, b.steps, stepsEqual))
	case exprValue:
		b, ok := b.(exprValue)
		return ok && nodesEqual(a.node, b.node)
	}
	return false
}

func mapsEqual(a, b *Map) bool {
	if a.Len() != b.Len() {
		return false
	}
	for k, v := range a.All() {
		w, ok := b.Get(k)
		if !ok || !Equal(v, w) {
			return false
		}
	}
	return true
}

func stepsEqual(a, b step) bool {
	switch a := a.(type) {
	case setStep:
		b, ok := b.(setStep)
		return ok && a.target == b.target && nodesEqual(a.value, b.value)
	case resetStep:
		b, ok := b.(resetStep)
		return ok && slices.Equal(a.targets, b.targets)
	case toAssistantStep:
		b, ok := b.(toAssistantStep)
		return ok && a.message == b.message && a.hasContext == b.hasContext && Equal(a.context, b.context)
	case customStep:
		b, ok := b.(customStep)
		return ok && a.name == b.name && mapsEqual(a.params, b.params)
	default:
		return a == b
	}
}
