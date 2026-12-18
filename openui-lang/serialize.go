package openuilang

import "strings"

// Serializing a tree back to source text (spec §9.2), as lang-core's
// jsonToOpenUI does: the entry first, then every other element written as
// its own statement (children before parents), props by position with
// trailing optional nulls trimmed, then the non-null state defaults.
//
// Where lang-core writes its internal objects, this writes source that
// parses back to the same thing: a plan as its action calls, a binding as
// its $name, and object keys quoted when they are not names.

// serializer collects the named statements met while writing a tree.
type serializer struct {
	lib  *Library
	seen map[string]bool
	// stmts holds "id = text" for each named element, in post-order.
	stmts []namedStatement
}

type namedStatement struct{ id, text string }

// serializeProgram writes root and state as a program. A nil lib knows
// only the built-ins.
func serializeProgram(root *Element, state *Map, lib *Library) string {
	if lib == nil {
		lib = builtinLibrary()
	}
	s := serializer{lib: lib, seen: make(map[string]bool)}
	id := root.Statement
	if id == "" {
		id = "root"
	}
	b := append([]byte(id), " = "...)
	b = s.element(b, root)
	for _, st := range s.stmts {
		if st.id == id {
			continue
		}
		b = append(b, '\n')
		b = append(b, st.text...)
	}
	for name, v := range state.All() {
		if v == nil {
			continue
		}
		b = append(b, '\n')
		b = append(b, name...)
		b = append(b, " = "...)
		b = s.value(b, v)
	}
	return string(b)
}

// element writes el as a call: by the component's params, trailing
// optional nulls left out, or by its props in order when the library does
// not know it.
func (s *serializer) element(b []byte, el *Element) []byte {
	b = append(b, el.Name...)
	b = append(b, '(')
	def := s.lib.component(el.Name)
	if def == nil {
		i := 0
		for _, v := range el.Props.All() {
			b = s.sep(b, i)
			b = s.value(b, v)
			i++
		}
		return append(b, ')')
	}
	n := len(def.params)
	for n > 0 && !def.params[n-1].required && el.Prop(def.params[n-1].name) == nil {
		n--
	}
	for i, p := range def.params[:n] {
		b = s.sep(b, i)
		b = s.value(b, el.Prop(p.name))
	}
	return append(b, ')')
}

func (*serializer) sep(b []byte, i int) []byte {
	if i > 0 {
		b = append(b, ", "...)
	}
	return b
}

// value writes v. An element written as a statement becomes a reference
// to it, its statement collected once.
func (s *serializer) value(b []byte, v Value) []byte {
	switch v := v.(type) {
	case nil:
		return append(b, "null"...)
	case String:
		return appendJSONString(b, string(v))
	case Number:
		return append(b, numberToString(float64(v))...)
	case Bool:
		return appendBool(b, bool(v))
	case *Element:
		if v.Statement == "" {
			return s.element(b, v)
		}
		if !s.seen[v.Statement] {
			s.seen[v.Statement] = true
			text := s.element(append([]byte(v.Statement), " = "...), v)
			s.stmts = append(s.stmts, namedStatement{v.Statement, string(text)})
		}
		return append(b, v.Statement...)
	case exprValue:
		return s.node(b, v.node)
	case List:
		b = append(b, '[')
		for i, item := range v {
			b = s.sep(b, i)
			b = s.value(b, item)
		}
		return append(b, ']')
	case *Map:
		b = append(b, '{')
		i := 0
		for k, item := range v.All() {
			b = s.sep(b, i)
			b = appendKey(b, k)
			b = append(b, ": "...)
			b = s.value(b, item)
			i++
		}
		return append(b, '}')
	case *Plan:
		return s.plan(b, v)
	case Binding:
		return append(b, v...)
	}
	return append(b, "null"...)
}

func appendBool(b []byte, v bool) []byte {
	if v {
		return append(b, "true"...)
	}
	return append(b, "false"...)
}

// appendKey writes an object key: bare when it is a name
// (/^[A-Za-z_$][\w$]*$/), else quoted.
func appendKey(b []byte, k string) []byte {
	plain := k != "" && !isDigit(k[0])
	for i := range len(k) {
		if !isWord(k[i]) && k[i] != '$' {
			plain = false
			break
		}
	}
	if plain {
		return append(b, k...)
	}
	return appendJSONString(b, k)
}

// plan writes a plan as its action call, or as Action([…]) when it has
// other than one step (spec §6.3).
func (s *serializer) plan(b []byte, p *Plan) []byte {
	if len(p.steps) == 1 {
		return s.step(b, p.steps[0])
	}
	b = append(b, "Action(["...)
	for i, st := range p.steps {
		b = s.sep(b, i)
		b = s.step(b, st)
	}
	return append(b, "])"...)
}

func (s *serializer) step(b []byte, st step) []byte {
	switch st := st.(type) {
	case runStep:
		b = append(b, "@Run("...)
		b = append(b, st.statement...)
	case toAssistantStep:
		b = append(b, "@ToAssistant("...)
		b = appendJSONString(b, st.message)
		if st.hasContext {
			b = append(b, ", "...)
			b = s.value(b, st.context)
		}
	case openURLStep:
		b = append(b, "@OpenUrl("...)
		b = appendJSONString(b, st.url)
	case setStep:
		b = append(b, "@Set("...)
		b = append(b, st.target...)
		b = append(b, ", "...)
		b = s.node(b, st.value)
	case resetStep:
		b = append(b, "@Reset("...)
		b = append(b, strings.Join(st.targets, ", ")...)
	case customStep:
		b = append(b, '@')
		b = append(b, st.name...)
		b = append(b, '(')
		if def := s.lib.action(st.name); def != nil {
			for i, p := range def.params {
				b = s.sep(b, i)
				v, _ := st.params.Get(p.name)
				b = s.value(b, v)
			}
		} else {
			i := 0
			for _, v := range st.params.All() {
				b = s.sep(b, i)
				b = s.value(b, v)
				i++
			}
		}
	}
	return append(b, ')')
}

// node writes an expression (lang-core's serializeASTNode). Calls the
// library knows, except Action, keep their @.
func (s *serializer) node(b []byte, n node) []byte {
	switch n := n.(type) {
	case strNode:
		return appendJSONString(b, n.v)
	case numNode:
		return append(b, numberToString(n.v)...)
	case boolNode:
		return appendBool(b, n.v)
	case refNode:
		return append(b, n.name...)
	case missingNode:
		return append(b, n.name...)
	case stateNode:
		return append(b, n.name...)
	case resultNode:
		return append(b, n.name...)
	case listNode:
		b = append(b, '[')
		for i, item := range n.items {
			b = s.sep(b, i)
			b = s.node(b, item)
		}
		return append(b, ']')
	case mapNode:
		b = append(b, '{')
		for i, en := range n.entries {
			b = s.sep(b, i)
			b = appendKey(b, en.name)
			b = append(b, ": "...)
			b = s.node(b, en.value)
		}
		return append(b, '}')
	case binNode:
		p := n.op.precedence()
		b = s.operand(b, n.left, p)
		b = append(b, ' ')
		b = append(b, n.op.String()...)
		b = append(b, ' ')
		// Left-associative: a right operand binding no tighter needs parens.
		return s.operand(b, n.right, p+1)
	case notNode:
		return s.operand(append(b, '!'), n.x, precUnary)
	case negNode:
		return s.operand(append(b, '-'), n.x, precUnary)
	case condNode:
		b = s.operand(b, n.cond, 2)
		b = append(b, " ? "...)
		b = s.operand(b, n.then, 2)
		b = append(b, " : "...)
		return s.operand(b, n.els, 2)
	case memberNode:
		b = s.operand(b, n.x, precMember)
		b = append(b, '.')
		return append(b, n.field...)
	case indexNode:
		b = s.operand(b, n.x, precMember)
		b = append(b, '[')
		b = s.node(b, n.index)
		return append(b, ']')
	case assignNode:
		b = append(b, n.name...)
		b = append(b, " = "...)
		return s.node(b, n.x)
	case callNode:
		if s.lib.call(n.name) != nil && n.name != "Action" {
			b = append(b, '@')
		}
		b = append(b, n.name...)
		b = append(b, '(')
		for i, a := range n.args {
			b = s.sep(b, i)
			b = s.node(b, a)
		}
		return append(b, ')')
	case litNode:
		return s.value(b, n.v)
	default:
		// null, and nesting cut off.
		return append(b, "null"...)
	}
}

// operand writes n, in parens when it binds looser than least.
func (s *serializer) operand(b []byte, n node, least uint8) []byte {
	p := precMember + 1
	switch n := n.(type) {
	case condNode:
		p = precTernary
	case binNode:
		p = n.op.precedence()
	case notNode, negNode:
		p = precUnary
	default:
		// Anything else binds tightest.
	}
	if p >= least {
		return s.node(b, n)
	}
	b = append(b, '(')
	b = s.node(b, n)
	return append(b, ')')
}
