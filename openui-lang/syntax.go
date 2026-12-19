package openuilang

import (
	"slices"
	"strings"
)

// rawStatement is a statement as split from the tokens: `name = …`
// (spec §1.4).
type rawStatement struct {
	// id is the name; a state name keeps its $.
	id string
	// state reports a name written as $name.
	state bool
	// tokens are the expression's tokens, without newlines.
	tokens []token
	// start and end are byte offsets: the name, and the newline or end of
	// text that closes the statement.
	start, end int
	// endTok is the index of the token at end.
	endTok int
}

// splitStatements returns the statements in toks, which end with tokEOF as
// tokenize leaves them. A line without the `name =` shape is skipped
// (spec §1.4).
func splitStatements(toks []token) []rawStatement {
	var out []rawStatement
	pos := 0
	for {
		for toks[pos].kind == tokNewline {
			pos++
		}
		head := toks[pos]
		if head.kind == tokEOF {
			return out
		}
		pos++
		named := head.kind == tokIdent || head.kind == tokType || head.kind == tokState
		if !named || toks[pos].kind != tokEquals {
			pos = skipLine(toks, pos)
			continue
		}
		pos++
		from := pos
		pos = statementEnd(toks, pos)
		if pos == from {
			continue
		}
		out = append(out, rawStatement{
			id:     head.text,
			state:  head.kind == tokState,
			tokens: withoutNewlines(toks[from:pos:pos]),
			start:  head.start,
			end:    toks[pos].start,
			endTok: pos,
		})
	}
}

// skipLine returns the offset of the newline or tokEOF ending the line at
// pos.
func skipLine(toks []token, pos int) int {
	for toks[pos].kind != tokNewline && toks[pos].kind != tokEOF {
		pos++
	}
	return pos
}

// statementEnd returns the offset of the newline or tokEOF ending the
// expression that starts at pos. A newline continues the statement inside
// brackets, while a ternary's ? waits for its :, and before a line starting
// with ? (spec §1.4).
//
// Spec §1.4 rule 3 also continues a statement whose else-branch is still
// empty (a line ending in :). lang-core 1.3.1 does not: its ternary count
// closes at the :, so `x = c ? a :` ends the statement there. This port
// matches lang-core.
func statementEnd(toks []token, pos int) int {
	depth, ternary := 0, 0
	for ; toks[pos].kind != tokEOF; pos++ {
		switch toks[pos].kind {
		case tokNewline:
			if depth == 0 && ternary == 0 && !continuesTernary(toks, pos) {
				return pos
			}
		case tokLParen, tokLBrack, tokLBrace:
			depth++
		case tokRParen, tokRBrack, tokRBrace:
			depth = max(depth-1, 0)
		case tokQuestion:
			if depth == 0 {
				ternary++
			}
		case tokColon:
			// A : inside brackets separates an object key.
			if depth == 0 && ternary > 0 {
				ternary--
			}
		default:
			// Any other token is part of the expression.
		}
	}
	return pos
}

// continuesTernary reports whether the first token after the newline at
// pos and any blank lines is a ?.
func continuesTernary(toks []token, pos int) bool {
	for toks[pos].kind == tokNewline {
		pos++
	}
	return toks[pos].kind == tokQuestion
}

func isNewline(t token) bool { return t.kind == tokNewline }

// withoutNewlines returns toks without its newline tokens, sharing toks
// when it has none.
func withoutNewlines(toks []token) []token {
	if !slices.ContainsFunc(toks, isNewline) {
		return toks
	}
	return slices.DeleteFunc(slices.Clone(toks), isNewline)
}

// maxExprDepth bounds an expression tree's height, a literal being 1, and
// with it the parser's recursion. Text that would nest deeper is cut off
// as a tooDeepNode, and the rest of the expression is dropped, so a hostile
// program can exhaust the stack neither here nor in any later walk of the
// tree. lang-core has no limit; the Rust port bounds the recursion and each
// chain of operators apart, which lets chains in nested brackets add up.
const maxExprDepth = 64

// Binding powers of spec §1.5 not carried by a binOp.
const (
	precTernary uint8 = 1
	precUnary   uint8 = 8
	precMember  uint8 = 9
)

// parseExpression parses an expression with lang-core's Pratt parser
// (spec §1.5). It never fails: an unexpected token reads as null, and a
// missing closing token is assumed.
func parseExpression(toks []token) node {
	var p exprParser
	return p.parse(toks)
}

type exprParser struct {
	toks []token
	pos  int
	// level is the tree level of the node the next expr call parses, the
	// root being 1.
	level int
	// A stream can ask for the byte offset of the first read of a
	// particular state name, not a string, key or assignment target.
	findState string
	firstRead int
	// refs retains the last long list of plain references across pushes.
	refs *[]node
}

func (p *exprParser) parse(toks []token) node {
	p.toks, p.level, p.firstRead = toks, 1, -1
	n, _ := p.expr(0)
	return n
}

// tok returns the token ahead of the current one, tokEOF past the end.
func (p *exprParser) tok(ahead int) token {
	if i := p.pos + ahead; i < len(p.toks) {
		return p.toks[i]
	}
	return token{kind: tokEOF}
}

func (p *exprParser) cur() tokKind { return p.tok(0).kind }

// next returns the current token and advances, past the end too, as
// lang-core does.
func (p *exprParser) next() token {
	t := p.tok(0)
	p.pos++
	return t
}

func (p *exprParser) eat(k tokKind) {
	if p.cur() == k {
		p.pos++
	}
}

// tooDeep abandons the rest of the expression.
func (p *exprParser) tooDeep() (node, int) {
	p.pos = len(p.toks)
	return tooDeepNode{}, 1
}

// expr parses an expression whose operators bind tighter than minPrec,
// returning it with its height, which leaves the tree within maxExprDepth.
// Recursion stops a level early, so that the cut-off leaf fits.
func (p *exprParser) expr(minPrec uint8) (node, int) {
	room := maxExprDepth + 1 - p.level
	if room == 1 {
		return p.tooDeep()
	}
	p.level++
	defer func() { p.level-- }()
	left, h := p.prefix()
	for h <= room && p.infix() > minPrec {
		left, h = p.postfix(left, h)
	}
	if h > room {
		return p.tooDeep()
	}
	return left, h
}

// infix returns the binding power of the current token as an infix or
// postfix operator, 0 when it is neither.
func (p *exprParser) infix() uint8 {
	switch k := p.cur(); k {
	case tokQuestion:
		return precTernary
	case tokDot, tokLBrack:
		return precMember
	default:
		if op, ok := binOpOf(k); ok {
			return op.precedence()
		}
		return 0
	}
}

func binOpOf(k tokKind) (binOp, bool) {
	switch k {
	case tokPlus:
		return opAdd, true
	case tokMinus:
		return opSub, true
	case tokStar:
		return opMul, true
	case tokSlash:
		return opDiv, true
	case tokPercent:
		return opRem, true
	case tokEqEq:
		return opEq, true
	case tokNotEq:
		return opNe, true
	case tokGt:
		return opGt, true
	case tokLt:
		return opLt, true
	case tokGe:
		return opGe, true
	case tokLe:
		return opLe, true
	case tokAnd:
		return opAnd, true
	case tokOr:
		return opOr, true
	default:
		return 0, false
	}
}

func (p *exprParser) prefix() (node, int) {
	t := p.next()
	switch t.kind {
	case tokStr:
		return strNode{t.text}, 1
	case tokNum:
		return numNode{t.num}, 1
	case tokTrue, tokFalse:
		return boolNode{t.kind == tokTrue}, 1
	case tokIdent:
		return refNode{t.text}, 1
	case tokLBrack:
		items, h := p.items(tokRBrack)
		return listNode{items}, h + 1
	case tokLBrace:
		return p.object()
	case tokState:
		if p.cur() != tokEquals {
			if p.firstRead < 0 && t.text == p.findState {
				p.firstRead = t.start
			}
			return stateNode{t.text}, 1
		}
		p.pos++
		x, h := p.expr(0)
		return assignNode{name: t.text, x: x}, h + 1
	case tokType:
		// Built-ins need their @; only Action works without it (spec §1.5).
		if p.cur() == tokLParen && (!isBuiltin(t.text) || t.text == "Action") {
			return p.call(t.text, false)
		}
		return refNode{t.text}, 1
	case tokAt:
		if p.cur() == tokLParen {
			return p.call(t.text, !isBuiltin(t.text))
		}
		return refNode{t.text}, 1
	case tokNot:
		x, h := p.expr(precUnary)
		return notNode{x}, h + 1
	case tokMinus:
		x, h := p.expr(precUnary)
		return negNode{x}, h + 1
	case tokLParen:
		x, h := p.expr(0)
		p.eat(tokRParen)
		return x, h
	default:
		// Any other token is skipped and reads as null.
		return nullNode{}, 1
	}
}

// postfix applies the infix or postfix operator at the current token to
// left, whose height is h.
func (p *exprParser) postfix(left node, h int) (node, int) {
	if op, ok := binOpOf(p.cur()); ok {
		p.pos++
		right, rh := p.expr(op.precedence())
		return binNode{op: op, left: left, right: right}, max(h, rh) + 1
	}
	switch p.next().kind {
	case tokQuestion:
		then, th := p.expr(0)
		p.eat(tokColon)
		els, eh := p.expr(0)
		return condNode{cond: left, then: then, els: els}, max(h, th, eh) + 1
	case tokDot:
		return memberNode{x: left, field: p.key()}, h + 1
	default: // tokLBrack
		index, ih := p.expr(0)
		p.eat(tokRBrack)
		return indexNode{x: left, index: index}, max(h, ih) + 1
	}
}

// key reads an object key or a field name: a name, string, number or $name
// (without its $); any other token reads as "?" (spec §1.5).
func (p *exprParser) key() string {
	t := p.next()
	switch t.kind {
	case tokIdent, tokType, tokStr:
		return t.text
	case tokNum:
		return numberToString(t.num)
	case tokState:
		return t.text[1:]
	default:
		return "?"
	}
}

// call parses the arguments of `Name(…)` or `@name(…)` at their (; fn
// marks a library function or action.
func (p *exprParser) call(name string, fn bool) (node, int) {
	p.pos++
	args, h := p.items(tokRParen)
	return callNode{name: name, args: args, fn: fn}, h + 1
}

// items parses expressions up to the closing token, with optional commas
// between them (spec §1.5), returning them with their greatest height.
func (p *exprParser) items(closing tokKind) ([]node, int) {
	var items []node
	h := 0
	if closing == tokRBrack && p.refs != nil && p.level < maxExprDepth {
		if refs := p.referenceList(); refs != nil {
			return refs, 1
		}
	}
	for p.cur() != closing && p.cur() != tokEOF {
		x, xh := p.expr(0)
		items = append(items, x)
		h = max(h, xh)
		p.eat(tokComma)
	}
	p.eat(closing)
	return items, h
}

// referenceList recognizes [a, b, ...] as it arrives. A comma or ] after
// each name rules out calls and operators. Otherwise leave the cursor alone
// for the full parser. Names own their bytes so reusing them cannot pin
// successive copies of the unfinished statement.
func (p *exprParser) referenceList() []node {
	i := p.pos
	for i+1 < len(p.toks) && (p.toks[i].kind == tokIdent || p.toks[i].kind == tokType) {
		if p.toks[i+1].kind != tokComma {
			i++
			break
		}
		i += 2
	}
	n := (i - p.pos + 1) / 2
	if n < shareListAt || i >= len(p.toks) || p.toks[i].kind != tokRBrack {
		return nil
	}
	refs := *p.refs
	j := 0
	for j < min(n, len(refs)) && refs[j].(refNode).name == p.toks[p.pos+2*j].text {
		j++
	}
	if j < len(refs) {
		next := make([]node, j, n)
		copy(next, refs)
		refs = next
	}
	for ; j < n; j++ {
		refs = append(refs, refNode{strings.Clone(p.toks[p.pos+2*j].text)})
	}
	p.pos = i + 1
	*p.refs = refs
	return slices.Clip(refs)
}

func (p *exprParser) object() (node, int) {
	var entries []namedArg
	h := 0
	for p.cur() != tokRBrace && p.cur() != tokEOF {
		key := p.key()
		p.eat(tokColon)
		x, xh := p.expr(0)
		entries = append(entries, namedArg{name: key, value: x})
		h = max(h, xh)
		p.eat(tokComma)
	}
	p.eat(tokRBrace)
	return mapNode{entries}, h + 1
}
