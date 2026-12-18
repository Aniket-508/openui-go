package openuilang

import (
	"slices"
	"strings"
)

// Stream parses a program arriving a chunk at a time (spec §4), as a model
// streams it: every chunk gives a program to render. Completed statements
// are parsed and materialized once and kept; only the pending tail is
// parsed again, closed as needed, so a long stream costs about what parsing
// its text once does. At the end of the stream the program is the one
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
	// fenced reports a ``` fence in the text, found by searching it up to
	// checked. A fence can change what came before it, so the whole text is
	// then prepared again on every chunk, as cleaned.
	fenced  bool
	checked int
	cleaned string
	// Without a fence, each line is prepared once it is complete: clean
	// holds the prepared text, its complete lines first. They cover lines
	// bytes of buf and cleanLines bytes of clean, and quote is the string
	// open at their end.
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
// doneTo. Statement boundaries are found in prepared text, never in raw
// markdown.
func (s *Stream) rest() string {
	text := s.buf.String()
	if !s.fenced && strings.Contains(text[max(s.checked-2, 0):], "```") {
		s.fenced = true
		s.cleaned = string(s.clean[:s.doneTo])
		s.clean = nil
	}
	s.checked = len(text)
	if s.fenced {
		next := prepare(text)
		if !strings.HasPrefix(next, s.cleaned[:s.doneTo]) {
			// The completed part moved, as when an opening fence arrives:
			// parse again from the start (spec §4, rule 4).
			s.doneTo, s.open, s.done, s.memos = 0, openings{}, stmtTable{}, [2]*memoCache{}
		}
		s.cleaned = next
		return next[s.doneTo:]
	}
	// Without a fence, preparing is stripping comments, line by line; the
	// whitespace around the text is trimmed with the pending statement.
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
	s.clean, _ = appendStripped(s.clean[:s.cleanLines], text[s.lines:], s.quote)
	return string(s.clean[s.doneTo:])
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
	toks := tokenize(rest)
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
	rest := s.rest()
	pending := jsTrim(rest[s.scan(rest):])
	// The pending statement closes what the whole text leaves open, as in
	// Parse.
	open := s.open.clone()
	open.scan(pending)
	closed, incomplete := open.close(pending)
	var list []statement
	if pending != "" {
		list = parseStatements(closed)
	}
	if len(list) == 0 && len(s.done.list) == 0 {
		return emptyProgram(pending == "" || incomplete)
	}
	kept := list[:0]
	ids := make(map[string]bool, len(list))
	for _, st := range list {
		// While streaming, a statement that needed closing never replaces
		// a completed one; the end completes it (spec §4, rules 3 and 7).
		if incomplete && !complete && s.done.has(st.id) {
			continue
		}
		ids[st.id] = true
		kept = append(kept, st)
	}
	var partial *partialRef
	if !complete {
		if name := trailingState(s.buf.String()); name != "" &&
			strings.HasSuffix(pending, name) && !mentions(pending[:len(pending)-len(name)], name) {
			partial = &partialRef{name: name, statements: ids}
		}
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

// mentions reports name in text not followed by a word character.
func mentions(text, name string) bool {
	for {
		i := strings.Index(text, name)
		if i < 0 {
			return false
		}
		text = text[i+len(name):]
		if text == "" || !isWord(text[0]) {
			return true
		}
	}
}
