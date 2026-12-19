package openuilang

import (
	"slices"
	"strings"
)

// Stream parses a program arriving a chunk at a time (spec §4), as a model
// streams it: every chunk gives a program to render. Completed statements
// are parsed and materialized once and kept; only the pending tail is
// parsed again, closed as needed. Each push still assembles a snapshot of
// the page. At the end of the stream the program is the one
// [Parse] gives for the whole text.
//
// This follows lang-core's createStreamParser, except where the spec says
// otherwise: statements end where Parse ends them (spec §1.4), and the end
// of the stream completes a pending redefinition of an earlier name (spec
// §4, rule 7). Make one with [NewStream]: the zero Stream is not usable. A
// Stream is not safe for concurrent use; the programs it returns are.
type Stream struct {
	lib *Library
	buf strings.Builder
	// ended reports that End was called: the next chunk starts a new stream
	// (spec §4, rule 7).
	ended bool
	// fence is the end of the last ``` in buf up to checked, or zero.
	// source is the text selected by the fences before stripping comments.
	fence, checked int
	source         string
	// Each line is prepared once it is complete: clean holds the prepared
	// text, its complete lines first. They cover lines bytes of source and
	// cleanLines bytes of clean, and quote is the string open at their end.
	clean             []byte
	lines, cleanLines int
	quote             byte
	// doneTo is how far into the prepared text the completed statements
	// reach, and open is what they leave open.
	doneTo int
	open   openings
	done   stmtTable
	// memos keep the completed statements materialized across chunks: one
	// for programs that needed closing, which check less (spec §8.2), and
	// one for programs that did not.
	memos [2]*memoCache
	work  streamWork
}

// For small lists, allocating directly is cheaper than comparing snapshots.
const shareListAt = 16

// streamWork is private to a stream. Only immutable, capacity-limited
// snapshots, never these scratch buffers, escape to a Program.
type streamWork struct {
	tokens              []token
	refs                []node
	reached             []bool
	children            List
	unresolved, orphans nameBuffer
}

// nameBuffer collects names in traversal order. When a page starts with
// forward references the unresolved names usually shrink by a prefix;
// orphans often grow by appending. Both can share the previous snapshot.
type nameBuffer struct {
	buf, last []string
}

func (b *nameBuffer) publish(names []string) []string {
	if len(names) == 0 {
		b.last = nil
		return nil
	}
	switch {
	case len(names) <= len(b.last) && slices.Equal(names, b.last[len(b.last)-len(names):]):
		b.last = b.last[len(b.last)-len(names):]
	case len(names) > len(b.last) && slices.Equal(names[:len(b.last)], b.last):
		b.last = append(b.last, names[len(b.last):]...)
	default:
		b.last = slices.Clone(names)
	}
	clear(names)
	b.buf = names[:0]
	return slices.Clip(b.last)
}

func (s *Stream) tokenize(text string) []token {
	clear(s.work.tokens)
	s.work.tokens = appendTokens(s.work.tokens[:0], text)
	return s.work.tokens
}

// NewStream returns a stream parsing against lib. A nil lib knows only the
// built-ins.
func NewStream(lib *Library) *Stream {
	if lib == nil {
		lib = builtinLibrary()
	}
	return &Stream{lib: lib}
}

// Push adds chunk and returns the program so far. A $name ending the text
// may still grow, so it declares no state until more text or the end
// arrives. After End, chunk starts a new stream.
func (s *Stream) Push(chunk string) *Program {
	if s.ended {
		s.Reset()
	}
	s.buf.WriteString(chunk)
	return s.result(false)
}

// End ends the stream and returns the final program (spec §4, rule 7).
func (s *Stream) End() *Program {
	s.ended = true
	return s.result(true)
}

// Reset empties the stream for a new text.
func (s *Stream) Reset() {
	*s = Stream{lib: s.lib}
}

// Text returns the text pushed so far.
func (s *Stream) Text() string { return s.buf.String() }

// rest prepares the text pushed so far (spec §1.2) and returns it from
// doneTo, reporting whether the end of the chunk survived preparation.
// Statement boundaries are found in prepared text, never in raw markdown.
func (s *Stream) rest() (string, bool) {
	text, atEnd := s.buf.String(), true
	from := max(s.checked-2, 0) // a fence may straddle two chunks
	if i := strings.LastIndex(text[from:], "```"); i >= 0 {
		s.fence = from + i + 3
	}
	s.checked = len(text)
	if s.fence != 0 {
		start := skipJSSpace(text, 0)
		text, atEnd = fencedSource(jsTrimEnd(text[start:]), s.fence-start)
		if !strings.HasPrefix(text, s.source) {
			// A new block can replace even the lookahead that settled the
			// last statement: a ? now continues it (spec §1.4).
			s.lines, s.cleanLines, s.quote = 0, 0, 0
			s.work = streamWork{}
			s.doneTo, s.open, s.done, s.memos = 0, openings{}, stmtTable{}, [2]*memoCache{}
		}
	}
	s.source = text
	// Strip comments line by line; the whitespace around the text is
	// trimmed with the pending statement.
	for {
		nl := strings.IndexByte(text[s.lines:], '\n')
		if nl < 0 {
			break
		}
		s.clean, s.quote = appendStripped(s.clean[:s.cleanLines], text[s.lines:s.lines+nl], s.quote)
		s.clean = append(s.clean, '\n')
		s.lines += nl + 1
		s.cleanLines = len(s.clean)
	}
	line := text[s.lines:]
	s.clean, _ = appendStripped(s.clean[:s.cleanLines], line, s.quote)
	// A comment may end in the same $name as the code before it.
	atEnd = atEnd && len(s.clean)-s.cleanLines == len(line)
	// Tokens retain substrings. Give them only the pending tail, never a
	// fresh copy of all the fenced blocks joined so far.
	return string(s.clean[s.doneTo:]), atEnd
}

// scan moves the statements of rest, the prepared text from doneTo, that
// are complete into done, returning where the pending text starts. The
// statements are split as Parse splits them, from the tokens (spec §1.4).
func (s *Stream) scan(rest string) int {
	// Only a newline with text after it completes a statement: without one,
	// the pending statement, which may be long, is not lexed twice.
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 || jsTrim(rest[nl:]) == "" {
		return 0
	}
	toks := s.tokenize(rest)
	end := 0
	for _, raw := range splitStatements(toks) {
		if !settled(toks, raw.endTok, len(rest)) {
			break
		}
		if s.done.set(classify(raw, parseExpression(raw.tokens))) {
			// What the completed statements materialize to changes with
			// the one replaced.
			s.memos = [2]*memoCache{}
		}
		end = raw.end + 1
	}
	s.open.scan(rest[:end])
	s.doneTo += end
	return end
}

// settled reports that the statement closed by toks[i] is complete (spec §4,
// rule 1): toks[i] is a newline, and a token after it has arrived that does
// not go on with the statement, which splitStatements saw to, and is not a
// / ending the text, which may yet start a comment.
func settled(toks []token, i, size int) bool {
	if toks[i].kind != tokNewline {
		return false
	}
	for toks[i].kind == tokNewline {
		i++
	}
	t := toks[i]
	return t.kind != tokEOF && (t.kind != tokSlash || t.start+1 < size)
}

// result returns the program so far; complete once the stream has ended.
func (s *Stream) result(complete bool) *Program {
	rest, atEnd := s.rest()
	pending := jsTrim(rest[s.scan(rest):])
	// The pending statement closes what the whole text leaves open, as in
	// Parse.
	open := s.open.clone()
	open.scan(pending)
	closed, incomplete := open.close(pending)
	var partial *partialRef
	if !complete && atEnd {
		if name := trailingState(s.buf.String()); name != "" && strings.HasSuffix(pending, name) {
			partial = &partialRef{name: name, start: len(pending) - len(name)}
		}
	}
	var list []statement
	if pending != "" {
		list = parseStatements(s.tokenize(closed), partial, &s.work.refs)
	}
	if len(list) == 0 && len(s.done.list) == 0 {
		return emptyProgram(pending == "" || incomplete)
	}
	kept := list[:0]
	for _, st := range list {
		// While streaming, a statement that needed closing never replaces
		// a completed one; the end completes it (spec §4, rules 3 and 7).
		if incomplete && !complete && s.done.has(st.id) {
			continue
		}
		kept = append(kept, st)
	}
	return build(&s.done, kept, partial, incomplete, s.lib, s.memo(kept, incomplete), newBudget())
}

// memo returns the memo for a program of the completed statements with
// pending laid over them, closed or not.
func (s *Stream) memo(pending []statement, incomplete bool) *memoCache {
	if slices.ContainsFunc(pending, func(st statement) bool { return s.done.has(st.id) }) {
		// What the completed statements materialize to changes with the
		// one replaced, for this program only.
		return newMemoCache()
	}
	i := 0
	if incomplete {
		i = 1
	}
	if s.memos[i] == nil {
		s.memos[i] = newMemoCache()
		s.memos[i].work = &s.work
	}
	return s.memos[i]
}

// trailingState returns the $name ending text (/\$\w+$/), or "".
func trailingState(text string) string {
	i := len(text)
	for i > 0 && isWord(text[i-1]) {
		i--
	}
	if i == 0 || i == len(text) || text[i-1] != '$' {
		return ""
	}
	return text[i-1:]
}
