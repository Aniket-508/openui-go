package openuilang

import (
	"math"
	"strconv"
	"strings"
)

// Checking values against a param's JSON Schema (spec §8.2, §8.4), with the
// edge rule: a schema default steps in, an optional prop or a list item is
// left out, and a required one makes its parent invalid.

// checkResult is what checking a value gave.
type checkResult uint8

const (
	// checkSame: the value passes as it is.
	checkSame checkResult = iota
	// checkChanged: the value passes once cleaned; use the returned copy.
	checkChanged
	// checkInvalid: the value fails and was reported.
	checkInvalid
)

// resolution is what stands in for an invalid value.
type resolution uint8

const (
	// resolveDefault: the schema default replaces it.
	resolveDefault resolution = iota
	// resolveParent: it was required, so its parent is invalid too.
	resolveParent
	// resolveOmit: it was optional, so it is left out.
	resolveOmit
)

// resolveInvalid applies the edge rule to an invalid value: the default when
// there is one (even null), else the parent fails when the value was
// required, else the value is left out.
func resolveInvalid(required bool, def Value, hasDefault bool) (Value, resolution) {
	switch {
	case hasDefault:
		return def, resolveDefault
	case required:
		return nil, resolveParent
	}
	return nil, resolveOmit
}

// issue is a problem being reported, without its place.
type issue interface{ code() string }

type (
	typeMismatch    struct{ expected, actual string }
	missingRequired struct{ signature string }
	nullRequired    struct{ signature string }
	// unknownComponent lists the library's components in its message.
	unknownComponent struct{}
	inlineReserved   struct{}
	excessArgs       struct{ declared, got int }
	unknownFunction  struct{}
	queryCycle       struct{ cycle []string }
	noRoot           struct{ reason noRootReason }
	// notAllowed is a call a checking profile forbids; hint says what it
	// allows.
	notAllowed  struct{ hint string }
	unknownTool struct{ tools []string }
	tooDeep     struct{}
	tooLarge    struct{}
)

// noRootReason says why a program has no usable entry (spec §2.2).
type noRootReason uint8

const (
	noRootMissing noRootReason = iota
	noRootNotComponent
	// noRootFallback: a fallback entry renders, so the problem is a warning.
	noRootFallback
)

func (typeMismatch) code() string     { return "type-mismatch" }
func (missingRequired) code() string  { return "missing-required" }
func (nullRequired) code() string     { return "null-required" }
func (unknownComponent) code() string { return "unknown-component" }
func (inlineReserved) code() string   { return "inline-reserved" }
func (excessArgs) code() string       { return "excess-args" }
func (unknownFunction) code() string  { return "unknown-function" }
func (queryCycle) code() string       { return "query-cycle" }
func (noRoot) code() string           { return "no-root" }
func (notAllowed) code() string       { return "not-allowed" }
func (unknownTool) code() string      { return "unknown-tool" }
func (tooDeep) code() string          { return "too-deep" }
func (tooLarge) code() string         { return "too-large" }

// report collects problems, each naming the statement being worked on.
type report struct {
	// lib supplies component names and signatures for hints. It must not be
	// nil: use builtinLibrary() for a program parsed without a library.
	lib     *Library
	errors  []Problem
	current string
	// partial reports text that may still grow: enum checks and required
	// keys wait for the stream to end (spec §8.2).
	partial bool
	// path is the JSON pointer of the value checkValue is at. It grows and
	// shrinks in place and becomes a string only for a reported problem, so
	// checking a list of n valid items formats no paths at all.
	path []byte
}

// pushHere reports is on component at the value being checked.
func (r *report) pushHere(component string, is issue) {
	r.push(component, string(r.path), is)
}

// descend appends "/" + key to the path and returns the length to restore.
func (r *report) descend(key string) int {
	n := len(r.path)
	r.path = append(append(r.path, '/'), key...)
	return n
}

// descendIndex appends "/" + i to the path and returns the length to restore.
func (r *report) descendIndex(i int) int {
	n := len(r.path)
	r.path = strconv.AppendInt(append(r.path, '/'), int64(i), 10)
	return n
}

// push reports is on component at path, a JSON pointer such as "/title" or
// "" for the component itself.
func (r *report) push(component, path string, is issue) {
	message, hint := r.describe(component, path, is)
	p := Problem{
		Source:      SourceParser,
		Code:        is.code(),
		StatementID: r.current,
		Component:   component,
		Path:        path,
		Message:     message,
		Hint:        hint,
	}
	if nr, ok := is.(noRoot); ok && nr.reason == noRootFallback {
		p.Severity = "warning"
	}
	r.errors = append(r.errors, p)
}

// describe words an issue as lang-core does (parser/validation.ts for the
// message, parser/enrich-errors.ts for the hint), since hosts hand both to
// the model (spec §8.3). too-deep, too-large, not-allowed and unknown-tool
// have no lang-core counterpart.
func (r *report) describe(component, path string, is issue) (message, hint string) {
	switch is := is.(type) {
	case typeMismatch:
		return `field "` + path + `" expects ` + is.expected + " but got " + is.actual, ""
	case missingRequired:
		return `missing required field "` + path + `"` + withSignature(is.signature), r.lib.signatureHint(component)
	case nullRequired:
		return `required field "` + path + `" cannot be null` + withSignature(is.signature), r.lib.signatureHint(component)
	case unknownComponent:
		message = `Unknown component "` + component + `" — not found in catalog or builtins`
		if len(r.lib.catalog) > 0 {
			message += ". Available components: " + strings.Join(r.lib.catalog, ", ")
		}
		if len(r.lib.names) > 0 {
			hint = "Available components: " + strings.Join(r.lib.names, ", ")
		}
		return message, hint
	case inlineReserved:
		return component + "() must be declared as a top-level statement, not used inline as a value",
			"Declare as a top-level statement: myVar = " + component + "(...)"
	case excessArgs:
		return component + " takes " + strconv.Itoa(is.declared) + " arg(s), got " + strconv.Itoa(is.got) +
			" (" + strconv.Itoa(is.got-is.declared) + " excess dropped)", ""
	case unknownFunction:
		return `Unknown function "@` + component + `": not a built-in or action step. The call evaluates to null`, ""
	case queryCycle:
		return "Queries " + strings.Join(is.cycle, ", ") +
			" read each other's results, so none of them can run first. They do not run", ""
	case noRoot:
		switch {
		case is.reason == noRootNotComponent:
			return "root does not evaluate to a component", ""
		case is.reason == noRootFallback:
			return "No root statement. Rendering the first statement that calls the root component " + component, ""
		case component == "":
			return "No root statement", ""
		}
		return "No root statement, and no statement calls the root component " + component, ""
	case notAllowed:
		return component + " is not allowed here", is.hint
	case unknownTool:
		return `Unknown data tool "` + component + `"`, "Tools: " + strings.Join(is.tools, ", ")
	case tooDeep:
		return "Nested too deeply; the rest of it is left out",
			"Name parts as their own statements and keep nesting shallow"
	case tooLarge:
		return "The page grew too large to build; the rest is left out",
			"Use fewer repeated references and smaller lists"
	}
	return "", ""
}

func withSignature(signature string) string {
	if signature == "" {
		return ""
	}
	return " — signature: " + signature
}

// signature is a call's typed signature for messages, such as
// `Header(title*: string, variant: "a"|"b")`: required params starred, in
// positional order, so a model can fix swapped args.
func signature(name string, params []param) string {
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('(')
	for i, p := range params {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(p.name)
		if p.required {
			b.WriteByte('*')
		}
		if t := typeName(p.schema); t != "" {
			b.WriteString(": ")
			b.WriteString(t)
		}
	}
	b.WriteByte(')')
	return b.String()
}

// typeName is a schema's type for signatures and hints: a $ref's name, enum
// members as JSON joined by "|", a scalar type, or the schema's type. It is
// "" when the schema says none of these.
func typeName(schema Value) string {
	s, ok := schema.(*Map)
	if !ok {
		return ""
	}
	if ref := refName(s); ref != "" {
		return ref
	}
	if values, ok := enumValues(s); ok {
		var b []byte
		for i, v := range values {
			if i > 0 {
				b = append(b, '|')
			}
			b = appendJSON(b, v)
		}
		return string(b)
	}
	if t := scalarType(s); t != "" {
		return t
	}
	t, _ := s.Get("type")
	name, _ := t.(String)
	return string(name)
}

// refName is the last segment of a string $ref: "#/$defs/Card" is "Card".
func refName(s *Map) string {
	v, _ := s.Get("$ref")
	ref, _ := v.(String)
	return string(ref[strings.LastIndexByte(string(ref), '/')+1:])
}

// hasRef reports a string $ref, even one whose name is empty.
func hasRef(s *Map) bool {
	v, _ := s.Get("$ref")
	_, ok := v.(String)
	return ok
}

// enumValues returns the literals a schema allows: its enum list, else its
// const.
func enumValues(s *Map) (List, bool) {
	if v, ok := s.Get("enum"); ok {
		if list, ok := v.(List); ok {
			return list, true
		}
	}
	if v, ok := s.Get("const"); ok {
		return List{v}, true
	}
	return nil, false
}

// scalarType is a leaf schema's type as typeof names it, or "".
func scalarType(s *Map) string {
	t, _ := s.Get("type")
	switch t {
	case String("string"):
		return "string"
	case String("number"), String("integer"):
		return "number"
	case String("boolean"):
		return "boolean"
	}
	return ""
}

// composite reports a schema no plain value can be matched to on its own.
func composite(s *Map) bool {
	for _, k := range [...]string{"$ref", "anyOf", "oneOf", "allOf"} {
		if _, ok := s.Get(k); ok {
			return true
		}
	}
	return false
}

// typeOf is JavaScript's typeof for a value the checks see.
func typeOf(v Value) string {
	switch v.(type) {
	case String:
		return "string"
	case Number:
		return "number"
	case Bool:
		return "boolean"
	}
	return "object"
}

// jsType is typeof with lists as "array".
func jsType(v Value) string {
	if _, ok := v.(List); ok {
		return "array"
	}
	return typeOf(v)
}

// checkValue checks v against schema, reporting every violation. A changed
// value is a cleaned copy; v itself is never modified.
//
// A component is checked only for its position: its own args are checked
// apart. An unevaluated expression is left alone, as lang-core leaves the
// call or $name behind it. A binding or a plan is an object here, as lang-core
// sees the ReactiveAssign or {steps} it evaluates to.
func (r *report) checkValue(v, schema Value, component, path string) (Value, checkResult) {
	r.path = append(r.path[:0], path...)
	return r.check(v, schema, component)
}

// check is checkValue at r.path.
func (r *report) check(v, schema Value, component string) (Value, checkResult) {
	s, ok := schema.(*Map)
	if !ok {
		return v, checkSame
	}
	switch v := v.(type) {
	case nil, exprValue:
		return v, checkSame
	case *Element:
		return v, r.checkPosition(v, s, component)
	default:
		return r.checkData(v, s, component)
	}
}

// checkData checks a value that is plain data, dispatching on the schema's
// shape.
func (r *report) checkData(v Value, s *Map, component string) (Value, checkResult) {
	if composite(s) {
		return v, r.checkSlot(v, s, component)
	}
	switch t, _ := s.Get("type"); t {
	case String("object"):
		return r.checkObject(v, s, component)
	case String("array"):
		return r.checkList(v, s, component)
	}
	return v, r.checkLeaf(v, s, component)
}

// checkPosition checks a component in a slot. Slots that admit components
// ($ref, anyOf, oneOf, allOf) and unconstrained ones accept it; a slot
// declaring a plain-data shape never does.
func (r *report) checkPosition(el *Element, s *Map, component string) checkResult {
	if composite(s) {
		return checkSame
	}
	t, _ := s.Get("type")
	expected, isText := t.(String)
	_, isConst := s.Get("const")
	enum, _ := s.Get("enum")
	_, isEnum := enum.(List)
	if !isText && !isEnum && !isConst {
		return checkSame
	}
	if !isText {
		expected = "a literal value"
	}
	r.pushHere(component, typeMismatch{string(expected), `component "` + el.Name + `"`})
	return checkInvalid
}

// checkSlot checks data in a composite slot. Data in a slot that takes only
// components is a type-mismatch (spec §8.4); any other composite slot is
// not checked.
func (r *report) checkSlot(v Value, s *Map, component string) checkResult {
	refs := slotRefs(s)
	if len(refs) == 0 {
		return checkSame
	}
	for _, ref := range refs {
		if r.lib.components[ref] == nil {
			return checkSame
		}
	}
	actual := typeOf(v)
	if _, ok := v.(List); ok {
		actual = "array"
	} else if isObject(v) {
		actual = "plain object"
	}
	r.pushHere(component, typeMismatch{strings.Join(refs, " | "), actual})
	return checkInvalid
}

// slotRefs lists the $ref names a slot allows: one for a $ref, one per
// option of an anyOf or oneOf. It is nil when an option is not a $ref, so
// the slot does not take only components.
func slotRefs(s *Map) []string {
	options := List{s}
	for _, k := range [...]string{"anyOf", "oneOf"} {
		if v, _ := s.Get(k); v != nil {
			list, ok := v.(List)
			if !ok {
				return nil
			}
			options = list
			break
		}
	}
	refs := make([]string, 0, len(options))
	for _, o := range options {
		m, ok := o.(*Map)
		if !ok || !hasRef(m) {
			return nil
		}
		refs = append(refs, refName(m))
	}
	return refs
}

// checkObject checks an object slot: its type, its required keys (absent or
// null ones fill silently from their schema default), then each declared
// property, resolving invalid ones by the edge rule.
func (r *report) checkObject(v Value, s *Map, component string) (Value, checkResult) {
	obj, ok := v.(*Map)
	if !ok {
		r.pushHere(component, typeMismatch{"object", jsType(v)})
		return v, checkInvalid
	}
	props := mapField(s, "properties")
	required, _ := s.Get("required")
	reqs, _ := required.(List)
	var out *Map
	invalid := false
	// Required keys may still arrive while streaming.
	if !r.partial {
		for _, k := range reqs {
			key, ok := k.(String)
			if !ok {
				continue
			}
			present, has := obj.Get(string(key))
			if present != nil {
				continue
			}
			if def, ok := defaultOf(mapValue(props, string(key))); ok {
				if out == nil {
					out = obj.Clone()
				}
				out.Set(string(key), def)
				continue
			}
			n := r.descend(string(key))
			if has {
				r.pushHere(component, nullRequired{})
			} else {
				r.pushHere(component, missingRequired{})
			}
			r.path = r.path[:n]
			invalid = true
		}
	}
	for key, sub := range props.All() {
		item, has := obj.Get(key)
		if !has {
			continue
		}
		n := r.descend(key)
		next, res := r.check(item, sub, component)
		r.path = r.path[:n]
		switch res {
		case checkSame:
			continue
		case checkChanged:
		case checkInvalid:
			def, hasDefault := defaultOf(sub)
			var how resolution
			next, how = resolveInvalid(hasString(reqs, key), def, hasDefault)
			switch how {
			case resolveDefault:
			case resolveParent:
				invalid = true
				continue
			case resolveOmit:
				if out == nil {
					out = obj.Clone()
				}
				out.Delete(key)
				continue
			}
		}
		if out == nil {
			out = obj.Clone()
		}
		out.Set(key, next)
	}
	switch {
	case invalid:
		return v, checkInvalid
	case out != nil:
		return out, checkChanged
	}
	return v, checkSame
}

// mapValue returns m[key], or nil.
func mapValue(m *Map, key string) Value {
	v, _ := m.Get(key)
	return v
}

// checkList checks a list slot. Invalid items are left out; error paths keep
// the original indices.
func (r *report) checkList(v Value, s *Map, component string) (Value, checkResult) {
	items, ok := v.(List)
	if !ok {
		r.pushHere(component, typeMismatch{"array", jsType(v)})
		return v, checkInvalid
	}
	schema := mapField(s, "items")
	if schema == nil {
		return v, checkSame
	}
	var out List
	for i, item := range items {
		n := r.descendIndex(i)
		next, res := r.check(item, schema, component)
		r.path = r.path[:n]
		if res != checkSame && out == nil {
			out = make(List, i, len(items))
			copy(out, items[:i])
		}
		if out != nil && res != checkInvalid {
			out = append(out, next)
		}
	}
	if out == nil {
		return v, checkSame
	}
	return out, checkChanged
}

// checkLeaf checks a scalar or enum leaf. Enum membership waits for the
// stream to end, since a partial literal may still grow into a member; a
// scalar type check runs while streaming, since a wrong type stays wrong
// (spec §8.2).
func (r *report) checkLeaf(v Value, s *Map, component string) checkResult {
	values, isEnum := enumValues(s)
	if !isEnum {
		expected := scalarType(s)
		if expected == "" || expected == typeOf(v) {
			return checkSame
		}
		r.pushHere(component, typeMismatch{expected, jsType(v)})
		return checkInvalid
	}
	if r.partial || isObject(v) {
		return checkSame
	}
	for _, e := range values {
		if sameValueZero(v, e) {
			return checkSame
		}
	}
	var b []byte
	b = append(b, "one of ["...)
	for i, e := range values {
		if i > 0 {
			b = append(b, ", "...)
		}
		b = appendJSON(b, e)
	}
	b = append(b, ']')
	r.pushHere(component, typeMismatch{string(b), string(appendJSON(nil, v))})
	return checkInvalid
}

// sameValueZero is Array.prototype.includes' comparison of a scalar with a
// schema literal.
func sameValueZero(v, e Value) bool {
	switch v := v.(type) {
	case Number:
		e, ok := e.(Number)
		return ok && (v == e || math.IsNaN(float64(v)) && math.IsNaN(float64(e)))
	case String:
		e, ok := e.(String)
		return ok && v == e
	case Bool:
		e, ok := e.(Bool)
		return ok && v == e
	}
	return false
}
