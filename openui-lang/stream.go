package openuilang

import "strings"

// Stream parses a program arriving a chunk at a time (spec §4), as a model
// streams it: every chunk gives a program to render. Completed statements
// are parsed once and kept; only the pending tail is parsed again, closed
// as needed. At the end of the stream the program is the one [Parse] gives
// for the whole text.
//
// This follows lang-core's createStreamParser. A Stream is not safe for
// concurrent use.
type Stream struct {
	lib *Library
	buf strings.Builder
	// cleaned is buf prepared (fences and comments out): statement
	// boundaries are found in it, never in raw markdown.
	cleaned string
	// doneTo is how far into cleaned the completed statements reach.
	doneTo int
	done   stmtTable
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
// arrives.
func (s *Stream) Push(chunk string) *Program {
	s.buf.WriteString(chunk)
	return s.result(false)
}

// End ends the stream and returns the final program (spec §4, rule 7).
func (s *Stream) End() *Program {
	return s.result(true)
}

// Reset empties the stream for a new text.
func (s *Stream) Reset() {
	*s = Stream{lib: s.lib}
}

// Text returns the text pushed so far.
func (s *Stream) Text() string { return s.buf.String() }

// add parses completed statement text into done.
func (s *Stream) add(text string) {
	t := jsTrim(text)
	if t == "" {
		return
	}
	for _, st := range parseStatements(t) {
		s.done.set(st)
	}
}

// refresh prepares the text again. When the completed part is no longer a
// prefix of it (an opening fence just arrived and moved everything), the
// completed statements are dropped and scanned again.
func (s *Stream) refresh() {
	next := prepare(s.buf.String())
	if !strings.HasPrefix(next, s.cleaned[:min(s.doneTo, len(s.cleaned))]) {
		s.doneTo = 0
		s.done = stmtTable{}
	}
	s.cleaned = next
}

// scan moves newly completed statements into done and returns where the
// pending one starts. A statement ends at a newline outside strings,
// brackets and an open ternary, unless the next line goes on with ? or :.
func (s *Stream) scan() int {
	b := s.cleaned
	depth, ternary := 0, 0
	var quote byte
	esc := false
	start := s.doneTo
	for i := s.doneTo; i < len(b); i++ {
		c := b[i]
		switch {
		case esc:
			esc = false
		case quote != 0 && c == '\\':
			esc = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth = max(depth-1, 0)
		case c == '?' && depth == 0:
			ternary++
		case c == ':' && depth == 0 && ternary > 0:
			ternary--
		case c == '\n' && depth == 0 && ternary == 0:
			peek := i + 1
			for peek < len(b) && (b[peek] == ' ' || b[peek] == '\t' || b[peek] == '\r' || b[peek] == '\n') {
				peek++
			}
			if peek < len(b) && b[peek] == '?' {
				continue
			}
			s.add(b[start:i])
			start = i + 1
			s.doneTo = i + 1
		}
	}
	return start
}

// result returns the program so far; complete once the stream has ended.
func (s *Stream) result(complete bool) *Program {
	s.refresh()
	pending := jsTrim(s.cleaned[s.scan():])
	if pending == "" {
		if len(s.done.order) == 0 {
			return emptyProgram(true)
		}
		return build(s.done.clone(), false, s.lib, nil)
	}
	closed, incomplete := autoClose(pending)
	list := parseStatements(closed)
	if len(list) == 0 {
		if len(s.done.order) == 0 {
			return emptyProgram(incomplete)
		}
		return build(s.done.clone(), incomplete, s.lib, nil)
	}
	all := s.done.clone()
	ids := make(map[string]bool, len(list))
	for _, st := range list {
		// A statement that needed closing never replaces a completed one.
		if incomplete && s.done.has(st.id) {
			continue
		}
		ids[st.id] = true
		all.set(st)
	}
	var partial *partialRef
	if !complete {
		if name := trailingState(s.buf.String()); name != "" &&
			strings.HasSuffix(pending, name) && !mentions(pending[:len(pending)-len(name)], name) {
			partial = &partialRef{name: name, statements: ids}
		}
	}
	return build(all, incomplete, s.lib, partial)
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
