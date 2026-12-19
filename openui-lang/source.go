package openuilang

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Preparing source text (spec §1.2): the program taken out of markdown
// fences, comments stripped, whitespace trimmed; and closing what a
// streaming text left open (spec §4).

// prepare returns input with fences, comments and surrounding whitespace
// removed, in the order of spec §1.2.
func prepare(input string) string {
	return jsTrim(stripComments(stripFences(jsTrim(input))))
}

// skipJSSpace returns the offset of the first byte at or after i that is
// not JavaScript whitespace (the regexp \s).
func skipJSSpace(s string, i int) int {
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !isJSSpace(r) {
			break
		}
		i += size
	}
	return i
}

// startsStatement reports text starting with `name =` or `$name =`, not
// `==`: lang-core's /^\s*\$?[A-Za-z_]\w*\s*=(?!=)/. The leading \s may span
// lines.
func startsStatement(text string) bool {
	i := skipJSSpace(text, 0)
	if i < len(text) && text[i] == '$' {
		i++
	}
	if i == len(text) || !isWordStart(text[i]) {
		return false
	}
	i = skipJSSpace(text, wordEnd(text, i))
	return i < len(text) && text[i] == '=' && (i+1 == len(text) || text[i+1] != '=')
}

// fenceLine matches lang-core's fence line,
// /^[ \t]*```[ \t]*([\w.+-]*)[ \t]*(.*?)[ \t]*\r?$/, returning the tag and
// the rest of the line. JavaScript's . matches no line terminator, so a \r
// before the end, a U+2028 or a U+2029 makes the line prose.
func fenceLine(line string) (tag, rest string, ok bool) {
	s, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), "```")
	if !ok {
		return "", "", false
	}
	s = strings.TrimLeft(s, " \t")
	n := 0
	for n < len(s) && (isWord(s[n]) || s[n] == '.' || s[n] == '+' || s[n] == '-') {
		n++
	}
	tag, s = s[:n], strings.TrimSuffix(s[n:], "\r")
	if strings.ContainsAny(s, "\r\u2028\u2029") {
		return "", "", false
	}
	return tag, strings.Trim(s, " \t"), true
}

// openerCode returns the code on a fence opener's line: ```openui root = …
// keeps the statement, and ```root = … reads the tag as its name.
func openerCode(tag, rest string) (string, bool) {
	if startsStatement(rest) {
		return rest, true
	}
	if tag != "" && strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "==") {
		return tag + " " + rest, true
	}
	return "", false
}

// codeScan tracks, across the lines of code, an open "…" string and the
// bracket depth, so that a fence line inside a string stays part of it.
type codeScan struct {
	open  bool
	depth int
}

func (st *codeScan) line(line string) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case st.open && c == '\\':
			i++
		case st.open:
			st.open = c != '"'
		case c == '"':
			st.open = true
		case c == '(' || c == '[' || c == '{':
			st.depth++
		case (c == ')' || c == ']' || c == '}') && st.depth > 0:
			st.depth--
		}
	}
}

// startsProgram reports a block whose first code line, after blank and
// comment lines, starts a statement.
func startsProgram(block string) bool {
	return startsStatement(skipCommentLines(block))
}

// skipCommentLines removes /^(\s*(\/\/|#)[^\n]*\n)+/: leading comment
// lines, each with its newline.
func skipCommentLines(s string) string {
	for {
		rest := s[skipJSSpace(s, 0):]
		if !strings.HasPrefix(rest, "//") && !strings.HasPrefix(rest, "#") {
			return s
		}
		nl := strings.IndexByte(rest, '\n')
		if nl < 0 {
			return s
		}
		s = rest[nl+1:]
	}
}

// stripFences returns the program out of markdown code fences, or input
// when no fence holds one (spec §1.2, step 1).
func stripFences(input string) string {
	if !strings.Contains(input, "```") {
		return input
	}
	code, _ := fencedSource(input, len(input))
	return code
}

// fencedSource selects the code from input, which contains a ```, and
// reports whether its last line was selected. A stream knows there are
// no more fences past fenceEnd.
func fencedSource(input string, fenceEnd int) (string, bool) {
	var blocks, outside, body []string
	inBody, script, lastLine := false, false, false
	var scan codeScan
	offset := 0
	for line := range strings.SplitSeq(input, "\n") {
		offset += len(line) + 1
		tag, rest, fence := "", "", false
		if !scan.open {
			tag, rest, fence = fenceLine(line)
		}
		if !fence {
			if script {
				continue
			}
			lastLine = offset > len(input)
			if inBody {
				body = append(body, line)
			} else {
				outside = append(outside, line)
			}
			// Outside a block only a statement and its continuation
			// lines are code, so a quote in prose opens no string.
			if scan.open || scan.depth > 0 || inBody || startsStatement(line) {
				scan.line(line)
			}
			continue
		}
		scan.depth = 0 // a fence line ends any statement
		if inBody {
			// Any fence line closes an open block; the rest of it is ignored.
			if !script {
				blocks = append(blocks, strings.Join(body, "\n"))
			}
			inBody, script = false, false
			continue
		}
		if strings.Contains(rest, "```") {
			continue // a ``` pair on one line is inline code in prose
		}
		inBody = true
		script = strings.EqualFold(tag, "openui-js")
		body = body[:0]
		if code, ok := openerCode(tag, rest); ok {
			body = append(body, code)
			lastLine = offset > len(input)
		} else if !script && len(blocks) == 0 && offset >= fenceEnd && offset < len(input) &&
			startsProgram(input[offset:]) {
			// The usual streaming case: one open block holding the whole
			// program. Don't split and rejoin all its lines on every push.
			return input[offset:], true
		}
	}
	if inBody && !script {
		blocks = append(blocks, strings.Join(body, "\n")) // unterminated (streaming)
	}
	if slices.ContainsFunc(blocks, startsProgram) {
		return strings.Join(blocks, "\n"), lastLine && inBody && !script
	}
	// No block starts a program: a stray closing fence, or helper blocks
	// after an unfenced program.
	unfenced := slices.ContainsFunc(outside, startsStatement)
	blank := !slices.ContainsFunc(blocks, func(b string) bool { return jsTrim(b) != "" })
	if unfenced || blank {
		return strings.Join(outside, "\n"), lastLine && !inBody
	}
	return strings.Join(blocks, "\n"), lastLine && inBody && !script
}

// stripComments removes // and # comments, and the whitespace before them,
// outside "…" and '…' strings, which may span lines (spec §1.2, step 2).
func stripComments(input string) string {
	if !strings.ContainsAny(input, "/#") {
		return input
	}
	b := make([]byte, 0, len(input))
	var quote byte
	for line, rest, more := strings.Cut(input, "\n"); ; line, rest, more = strings.Cut(rest, "\n") {
		b, quote = appendStripped(b, line, quote)
		if !more {
			break
		}
		b = append(b, '\n')
	}
	return string(b)
}

// appendStripped appends line to b without its comment, returning the
// quote of a string still open at its end. quote is the string open at the
// line's start, 0 for none. A stream strips each line once it is complete.
func appendStripped(b []byte, line string, quote byte) ([]byte, byte) {
	cut, quote := commentStart(line, quote)
	if cut < 0 {
		return append(b, line...), quote
	}
	return append(b, jsTrimEnd(line[:cut])...), quote
}

// commentStart returns the offset of the comment in line, or -1, and the
// quote of a string still open at its end. quote is the string open at the
// line's start, 0 for none.
func commentStart(line string, quote byte) (int, byte) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0 && c == '\\' && i+1 < len(line):
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' || c == '/' && i+1 < len(line) && line[i+1] == '/':
			return i, quote
		}
	}
	return -1, quote
}

// autoClose closes an unterminated string and the brackets left open in
// input, so that a streaming text parses (spec §4). It reports whether
// anything was open.
func autoClose(input string) (string, bool) {
	var o openings
	o.scan(input)
	return o.close(input)
}

// openings is what text left open, read left to right: a string, with an
// escape pending at its end, and the brackets not closed. A closing bracket
// that matches none is skipped. A stream keeps the openings of its completed
// statements, so that its pending one closes as the whole text would.
type openings struct {
	stack []byte
	quote byte
	esc   bool
}

func (o *openings) scan(text string) {
	for i := range len(text) {
		c := text[i]
		switch {
		case o.esc:
			o.esc = false
		case o.quote != 0 && c == '\\':
			o.esc = true
		case o.quote != 0:
			if c == o.quote {
				o.quote = 0
			}
		case c == '"' || c == '\'':
			o.quote = c
		case c == '(' || c == '[' || c == '{':
			o.stack = append(o.stack, c)
		case len(o.stack) > 0 && c == closer(o.stack[len(o.stack)-1]):
			o.stack = o.stack[:len(o.stack)-1]
		}
	}
}

// clone returns a copy that scans on without changing o.
func (o *openings) clone() openings {
	return openings{stack: slices.Clone(o.stack), quote: o.quote, esc: o.esc}
}

// close returns text with what is open closed, reporting whether anything
// was.
func (o *openings) close(text string) (string, bool) {
	if o.quote == 0 && len(o.stack) == 0 {
		return text, false
	}
	var b strings.Builder
	b.Grow(len(text) + len(o.stack) + 2)
	b.WriteString(text)
	if o.quote != 0 {
		if o.esc {
			b.WriteByte('\\')
		}
		b.WriteByte(o.quote)
	}
	for _, open := range slices.Backward(o.stack) {
		b.WriteByte(closer(open))
	}
	return b.String(), true
}

// closer returns the bracket that closes open.
func closer(open byte) byte {
	switch open {
	case '(':
		return ')'
	case '[':
		return ']'
	}
	return '}'
}
