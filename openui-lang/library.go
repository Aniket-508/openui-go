package openuilang

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Library is a component library read from its LibrarySpec (prompt.md §2):
// each component's positional params and their JSON Schemas, the library's
// functions and actions, and the built-ins every library has.
//
// A Library is immutable and safe for concurrent use.
type Library struct {
	id, version, root string
	spec              Value
	// defs is the schema's $defs as written, for error hints.
	defs       *Map
	components map[string]*component
	// names lists the components in the schema's properties order, which is
	// the order the library declared them in.
	names []string
	// catalog lists the components in $defs order: the order lang-core's
	// parser knows them in, used by unknown-component messages.
	catalog []string
	calls   map[string]*callDef
}

// param is one positional param of a component, function or action.
type param struct {
	name     string
	required bool
	// def is the schema's default, when hasDefault. A null default counts.
	def        Value
	hasDefault bool
	schema     Value
	// bindable reports a prop that takes a $name two-way: its signature
	// prints $binding<…> (spec §5.2).
	bindable bool
}

// callKind tells a call that computes a value from one that acts.
type callKind uint8

const (
	kindFunction callKind = iota
	kindAction
)

// callDef is a call the runtime knows: a built-in, or a library function or
// action.
type callDef struct {
	kind   callKind
	params []param
	// builtin calls coerce their args and are mapped by name, unvalidated.
	builtin bool
	// lazy calls read their args unevaluated (@Each, @Run, @Set, @Reset,
	// Action).
	lazy bool
	// paramsSchema is a library call's params as one object schema, and
	// returns its result's schema.
	paramsSchema Value
	returns      Value
}

// component is a component's params, in positional order, with the text the
// prompt shows for it.
type component struct {
	params      []param
	description string
	signature   string
}

// builtinCalls are the calls of every library: the built-in functions, the
// built-in actions, and Action, whose one param is required.
var builtinCalls = sync.OnceValue(func() map[string]*callDef {
	calls := make(map[string]*callDef, len(builtinFunctions)+len(builtinActions)+1)
	add := func(kind callKind, b builtinDef) {
		params := make([]param, len(b.params))
		for i, name := range b.params {
			params[i] = param{name: name}
		}
		calls[b.name] = &callDef{kind: kind, params: params, builtin: true, lazy: isLazyBuiltin(b.name)}
	}
	for _, b := range builtinFunctions {
		add(kindFunction, b)
	}
	for _, b := range builtinActions {
		add(kindAction, b)
	}
	calls["Action"] = &callDef{
		kind:    kindAction,
		params:  []param{{name: "steps", required: true}},
		builtin: true,
		lazy:    true,
	}
	return calls
})

// builtinLibrary is the library of a program parsed without one: the
// built-ins alone.
var builtinLibrary = sync.OnceValue(func() *Library {
	return &Library{components: map[string]*component{}, calls: builtinCalls()}
})

// bindingProp finds the props a signature prints as $binding<…>, the only
// place a LibrarySpec marks them (prompt.md §2.3).
var bindingProp = regexp.MustCompile(`(\w+)\??: \$binding<`)

// zodLazy matches the names zod gives untagged recursive types. lang-core's
// validation does not follow them.
var zodLazy = regexp.MustCompile(`^__schema\d+$`)

// ParseLibrary reads a LibrarySpec from its JSON text. See [NewLibrary].
func ParseLibrary(data []byte) (*Library, error) {
	spec, err := ParseJSON(data)
	if err != nil {
		return nil, fmt.Errorf("openuilang: reading library: %w", err)
	}
	// Nothing else holds spec: no copy is needed.
	return newLibrary(spec)
}

// NewLibrary reads a LibrarySpec (prompt.md §2): an object with id, version,
// root, schema and components. A bare library JSON Schema (the spec's schema
// alone) also works. Key order matters, since a component's properties order
// is its positional order, so build spec with [ParseJSON] rather than from
// a Go map.
//
// Like lang-core's createLibrary it fails when root names no component, or
// when a function or action reuses the name of a built-in, a component or
// another call (prompt.md §3.1).
//
// The library keeps a copy of spec: modifying spec afterwards does not
// change it.
func NewLibrary(spec Value) (*Library, error) {
	return newLibrary(copyValue(spec))
}

// newLibrary is NewLibrary on a spec nothing else holds.
func newLibrary(spec Value) (*Library, error) {
	top, ok := spec.(*Map)
	if !ok {
		return nil, errors.New("openuilang: library spec is not a JSON object")
	}
	schema := top
	if s, ok := top.Get("schema"); ok {
		if schema, ok = s.(*Map); !ok {
			return nil, errors.New("openuilang: library schema is not a JSON object")
		}
	}
	lib := &Library{
		id:         stringField(top, "id"),
		version:    stringField(top, "version"),
		root:       stringField(top, "root"),
		spec:       spec,
		defs:       mapField(schema, "$defs"),
		components: map[string]*component{},
		calls:      maps.Clone(builtinCalls()),
	}
	functions, actions := mapField(schema, "functions"), mapField(schema, "actions")
	data := lib.dataDefs(schema, actions)
	lib.compileComponents(top, schema, data)
	if lib.root != "" && lib.components[lib.root] == nil {
		return nil, fmt.Errorf("openuilang: root component %q was not found in components. Available components: %s",
			lib.root, strings.Join(lib.names, ", "))
	}
	for _, group := range [...]struct {
		calls *Map
		kind  callKind
		what  string
	}{{functions, kindFunction, "function"}, {actions, kindAction, "action"}} {
		for name, def := range group.calls.All() {
			if lib.calls[name] != nil || lib.components[name] != nil || isReserved(name) {
				return nil, fmt.Errorf("openuilang: %s %q collides with a built-in, component, function, or action of the same name",
					group.what, name)
			}
			params, _ := field(def, "params")
			returns, _ := field(def, "returns")
			// Literals and evaluated args use the same expanded schema. Don't
			// expand recursive refs a second time when naming the params.
			params = inlineRefs(params, data)
			lib.calls[name] = &callDef{
				kind:         group.kind,
				params:       compileParams(params, nil),
				paramsSchema: params,
				returns:      inlineRefs(returns, data),
			}
		}
	}
	return lib, nil
}

// dataDefs collects the $defs that are data shapes, never components: action
// slots and named prop types, which validate inline (prompt.md §2.3). With
// top-level properties, every $def it does not name is data; without, the
// action names are.
func (l *Library) dataDefs(schema, actions *Map) map[string]Value {
	properties := mapField(schema, "properties")
	data := map[string]Value{}
	for name, body := range l.defs.All() {
		if zodLazy.MatchString(name) {
			continue
		}
		var isData bool
		if properties != nil {
			_, isComponent := properties.Get(name)
			isData = !isComponent
		} else {
			_, isAction := actions.Get(name)
			isData = isAction || name == "ActionExpression" || name == "OpenUrl" || name == "ToAssistant"
		}
		if isData {
			data["#/$defs/"+name] = body
		}
	}
	return data
}

// compileComponents reads each component $def into its params.
func (l *Library) compileComponents(top, schema *Map, data map[string]Value) {
	properties := mapField(schema, "properties")
	info := mapField(top, "components")
	for name, def := range l.defs.All() {
		if properties != nil {
			if _, ok := properties.Get(name); !ok {
				continue
			}
		} else if _, ok := data["#/$defs/"+name]; ok {
			continue
		}
		about := mapField(info, name)
		signature := stringField(about, "signature")
		description, ok := field(def, "description")
		if _, isText := description.(String); !ok || !isText {
			description = String(stringField(about, "description"))
		}
		params := compileParams(def, data)
		for _, m := range bindingProp.FindAllStringSubmatch(signature, -1) {
			for i := range params {
				if params[i].name == m[1] {
					params[i].bindable = true
				}
			}
		}
		l.components[name] = &component{params: params, description: string(description.(String)), signature: signature}
		l.catalog = append(l.catalog, name)
	}
	if properties == nil {
		l.names = l.catalog
		return
	}
	for _, name := range properties.Keys() {
		if l.components[name] != nil {
			l.names = append(l.names, name)
		}
	}
}

// compileParams reads an object schema's properties as positional params.
func compileParams(def Value, data map[string]Value) []param {
	properties := mapField(asMap(def), "properties")
	required, _ := field(def, "required")
	reqs, _ := required.(List)
	params := make([]param, 0, properties.Len())
	for name, schema := range properties.All() {
		schema = inlineRefs(schema, data)
		p := param{name: name, required: hasString(reqs, name), schema: schema}
		p.def, p.hasDefault = defaultOf(schema)
		params = append(params, p)
	}
	return params
}

// inlineRefs replaces {"$ref": "#/$defs/Shape", …} with that shape's body
// plus the keys beside the $ref, so named data shapes validate as inline
// schemas. A recursive shape stays a $ref inside its own body.
func inlineRefs(v Value, data map[string]Value) Value {
	if len(data) == 0 {
		return v
	}
	out, _ := expandRefs(v, data, nil)
	return out
}

// expandRefs reports whether it replaced any refs. Unchanged parts of the
// schema can be shared with the library's immutable spec.
func expandRefs(v Value, data map[string]Value, inlining []string) (Value, bool) {
	switch v := v.(type) {
	case List:
		var out List
		for i, item := range v {
			if next, changed := expandRefs(item, data, inlining); changed {
				if out == nil {
					out = slices.Clone(v)
				}
				out[i] = next
			}
		}
		if out != nil {
			return out, true
		}
	case *Map:
		ref, _ := v.Get("$ref")
		if r, ok := ref.(String); ok {
			body, known := data[string(r)]
			if !known || slices.Contains(inlining, string(r)) {
				return v, false
			}
			inlining = append(inlining, string(r))
			body, _ = expandRefs(body, data, inlining)
			if _, ok := body.(*Map); ok && v.Len() == 1 {
				return body, true
			}
			out := spread(body)
			for k, item := range v.All() {
				if k != "$ref" {
					next, _ := expandRefs(item, data, inlining)
					out.Set(k, next)
				}
			}
			return out, true
		}
		var out *Map
		for k, item := range v.All() {
			if next, changed := expandRefs(item, data, inlining); changed {
				if out == nil {
					out = v.Clone()
				}
				out.Set(k, next)
			}
		}
		if out != nil {
			return out, true
		}
	}
	return v, false
}

// spread is {...v}: an object's own entries, a list's by index, else none.
func spread(v Value) *Map {
	switch v := v.(type) {
	case *Map:
		return v.Clone()
	case List:
		out := NewMap(len(v))
		for i, item := range v {
			out.Set(numberToString(float64(i)), item)
		}
		return out
	default:
		return NewMap(0)
	}
}

// defaultOf returns a schema fragment's default. A null default counts: it
// fills a missing required prop as null (spec §8.2).
func defaultOf(schema Value) (Value, bool) {
	return field(schema, "default")
}

// field reads key from v when v is an object.
func field(v Value, key string) (Value, bool) {
	m, ok := v.(*Map)
	if !ok {
		return nil, false
	}
	return m.Get(key)
}

// hasString reports whether list holds the string s.
func hasString(list List, s string) bool {
	for _, v := range list {
		if v, ok := v.(String); ok && string(v) == s {
			return true
		}
	}
	return false
}

// asMap returns v as an object, or nil.
func asMap(v Value) *Map {
	m, _ := v.(*Map)
	return m
}

// mapField returns m[key] when it is an object, else nil (an empty object).
func mapField(m *Map, key string) *Map {
	v, _ := m.Get(key)
	return asMap(v)
}

// stringField returns m[key] when it is a string, else "".
func stringField(m *Map, key string) string {
	v, _ := m.Get(key)
	s, _ := v.(String)
	return string(s)
}

// ID returns the library's id, or "".
func (l *Library) ID() string { return l.id }

// Version returns the library's version, or "".
func (l *Library) Version() string { return l.version }

// Root returns the root component's name, or "" when the library has none.
func (l *Library) Root() string { return l.root }

// Spec returns a copy of the LibrarySpec as read.
func (l *Library) Spec() Value { return copyValue(l.spec) }

// ComponentNames returns the component names in the order the library
// declares them.
func (l *Library) ComponentNames() []string { return slices.Clone(l.names) }

// component returns the named component, or nil.
func (l *Library) component(name string) *component { return l.components[name] }

// call returns a built-in, or one of the library's functions or actions, or
// nil.
func (l *Library) call(name string) *callDef { return l.calls[name] }

// function returns one of the library's own functions (not a built-in), or
// nil.
func (l *Library) function(name string) *callDef {
	if c := l.calls[name]; c != nil && !c.builtin && c.kind == kindFunction {
		return c
	}
	return nil
}

// action returns one of the library's own actions (not a built-in), or nil.
func (l *Library) action(name string) *callDef {
	if c := l.calls[name]; c != nil && !c.builtin && c.kind == kindAction {
		return c
	}
	return nil
}

// signatureHint is the short signature lang-core hints a missing or null
// required prop with (prompt.md §5.3): prop names from the component's $def,
// required ones starred. It is "" when the name has no $def with properties.
func (l *Library) signatureHint(name string) string {
	def := mapField(l.defs, name)
	properties := mapField(def, "properties")
	if properties == nil {
		return ""
	}
	required, _ := def.Get("required")
	reqs, _ := required.(List)
	var b strings.Builder
	b.WriteString("Signature: ")
	b.WriteString(name)
	b.WriteByte('(')
	for i, k := range properties.Keys() {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(k)
		if hasString(reqs, k) {
			b.WriteByte('*')
		}
	}
	b.WriteString(") — * marks required")
	return b.String()
}
