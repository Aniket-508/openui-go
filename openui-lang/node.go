package openuilang

import "slices"

// node is an expression as written (spec §1.5), with references resolved
// once the program is materialized.
//
//sumtype:decl
type node interface{ isNode() }

// callNode is a component, built-in, function, action or reserved call.
type callNode struct {
	name string
	args []node
	// named holds the args by param name once the library knows the call;
	// nil until then.
	named []namedArg
	// fn reports a call written with @ that is not a built-in: a library
	// function or action.
	fn bool
}

type namedArg struct {
	name  string
	value node
}

type (
	strNode  struct{ v string }
	numNode  struct{ v float64 }
	boolNode struct{ v bool }
	nullNode struct{}
	listNode struct{ items []node }
	mapNode  struct{ entries []namedArg }
	// refNode is a reference to a statement by name.
	refNode struct{ name string }
	// missingNode is a reference that did not resolve.
	missingNode struct{ name string }
	// stateNode is $name, with its $.
	stateNode struct{ name string }
	// resultNode is a query's or a mutation's result.
	resultNode struct {
		name     string
		mutation bool
	}
	binNode struct {
		op          binOp
		left, right node
	}
	notNode  struct{ x node }
	negNode  struct{ x node }
	condNode struct{ cond, then, els node }
	// memberNode is x.field.
	memberNode struct {
		x     node
		field string
	}
	// indexNode is x[index].
	indexNode struct{ x, index node }
	// assignNode is $name = value inside an expression.
	assignNode struct {
		name string
		x    node
	}
	// litNode is a value put in place of a loop variable (@Each).
	litNode struct{ v Value }
	// tooDeepNode is nesting cut off at the depth limit.
	tooDeepNode struct{}
)

func (callNode) isNode()    {}
func (strNode) isNode()     {}
func (numNode) isNode()     {}
func (boolNode) isNode()    {}
func (nullNode) isNode()    {}
func (listNode) isNode()    {}
func (mapNode) isNode()     {}
func (refNode) isNode()     {}
func (missingNode) isNode() {}
func (stateNode) isNode()   {}
func (resultNode) isNode()  {}
func (binNode) isNode()     {}
func (notNode) isNode()     {}
func (negNode) isNode()     {}
func (condNode) isNode()    {}
func (memberNode) isNode()  {}
func (indexNode) isNode()   {}
func (assignNode) isNode()  {}
func (litNode) isNode()     {}
func (tooDeepNode) isNode() {}

// binOp is a binary operator.
type binOp uint8

const (
	opAdd binOp = iota
	opSub
	opMul
	opDiv
	opRem
	opEq
	opNe
	opGt
	opLt
	opGe
	opLe
	opAnd
	opOr
)

var opText = [...]string{
	opAdd: "+", opSub: "-", opMul: "*", opDiv: "/", opRem: "%",
	opEq: "==", opNe: "!=", opGt: ">", opLt: "<", opGe: ">=", opLe: "<=",
	opAnd: "&&", opOr: "||",
}

func (op binOp) String() string { return opText[op] }

// precedence ranks operators from || (2) to * / % (7), as in spec §1.5.
func (op binOp) precedence() uint8 {
	switch op {
	case opOr:
		return 2
	case opAnd:
		return 3
	case opEq, opNe:
		return 4
	case opGt, opLt, opGe, opLe:
		return 5
	case opAdd, opSub:
		return 6
	default:
		return 7
	}
}

// walk calls f on every node of n, n first. It skips a call's named args:
// they repeat its args (or put a literal default in place of an invalid
// literal), so walking a materialized tree stays linear in its size.
func walk(n node, f func(node)) {
	if n == nil {
		return
	}
	f(n)
	switch n := n.(type) {
	case callNode:
		for _, a := range n.args {
			walk(a, f)
		}
	case listNode:
		for _, a := range n.items {
			walk(a, f)
		}
	case mapNode:
		for _, e := range n.entries {
			walk(e.value, f)
		}
	case binNode:
		walk(n.left, f)
		walk(n.right, f)
	case notNode:
		walk(n.x, f)
	case negNode:
		walk(n.x, f)
	case memberNode:
		walk(n.x, f)
	case assignNode:
		walk(n.x, f)
	case condNode:
		walk(n.cond, f)
		walk(n.then, f)
		walk(n.els, f)
	case indexNode:
		walk(n.x, f)
		walk(n.index, f)
	default:
		// Leaves: literals, references and placeholders have no children.
	}
}

// literal returns the value of a literal node, including lists and objects
// made only of literals.
func literal(n node) (Value, bool) {
	switch n := n.(type) {
	case strNode:
		return String(n.v), true
	case numNode:
		return Number(n.v), true
	case boolNode:
		return Bool(n.v), true
	case nullNode:
		return nil, true
	case listNode:
		out := make(List, len(n.items))
		for i, item := range n.items {
			v, ok := literal(item)
			if !ok {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	case mapNode:
		out := NewMap(len(n.entries))
		for _, e := range n.entries {
			v, ok := literal(e.value)
			if !ok {
				return nil, false
			}
			out.Set(e.name, v)
		}
		return out, true
	default:
		return nil, false
	}
}

// nodeOf returns a node that evaluates to v.
func nodeOf(v Value) node {
	switch v := v.(type) {
	case nil:
		return nullNode{}
	case String:
		return strNode{string(v)}
	case Number:
		return numNode{float64(v)}
	case Bool:
		return boolNode{bool(v)}
	case List:
		items := make([]node, len(v))
		for i, item := range v {
			items[i] = nodeOf(item)
		}
		return listNode{items}
	case *Map:
		entries := make([]namedArg, 0, v.Len())
		for k, item := range v.All() {
			entries = append(entries, namedArg{k, nodeOf(item)})
		}
		return mapNode{entries}
	case exprValue:
		return v.node
	default:
		return litNode{v}
	}
}

// nodesEqual reports structural equality of two expression trees.
func nodesEqual(a, b node) bool {
	switch a := a.(type) {
	case callNode:
		b, ok := b.(callNode)
		return ok && a.name == b.name && a.fn == b.fn &&
			slices.EqualFunc(a.args, b.args, nodesEqual) &&
			(a.named == nil) == (b.named == nil) && slices.EqualFunc(a.named, b.named, namedEqual)
	case listNode:
		b, ok := b.(listNode)
		return ok && slices.EqualFunc(a.items, b.items, nodesEqual)
	case mapNode:
		b, ok := b.(mapNode)
		return ok && slices.EqualFunc(a.entries, b.entries, namedEqual)
	case binNode:
		b, ok := b.(binNode)
		return ok && a.op == b.op && nodesEqual(a.left, b.left) && nodesEqual(a.right, b.right)
	case notNode:
		b, ok := b.(notNode)
		return ok && nodesEqual(a.x, b.x)
	case negNode:
		b, ok := b.(negNode)
		return ok && nodesEqual(a.x, b.x)
	case condNode:
		b, ok := b.(condNode)
		return ok && nodesEqual(a.cond, b.cond) && nodesEqual(a.then, b.then) && nodesEqual(a.els, b.els)
	case memberNode:
		b, ok := b.(memberNode)
		return ok && a.field == b.field && nodesEqual(a.x, b.x)
	case indexNode:
		b, ok := b.(indexNode)
		return ok && nodesEqual(a.x, b.x) && nodesEqual(a.index, b.index)
	case assignNode:
		b, ok := b.(assignNode)
		return ok && a.name == b.name && nodesEqual(a.x, b.x)
	case litNode:
		b, ok := b.(litNode)
		return ok && Equal(a.v, b.v)
	default:
		return a == b
	}
}

func namedEqual(a, b namedArg) bool {
	return a.name == b.name && nodesEqual(a.value, b.value)
}
