package openuilang

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// MessagePrefix starts every marker line of a stored message
// (prompt.md §7.1): "]]>openui:content?library=support%401.2.0",
// "]]>openui:context", "]]>openui:end".
const MessagePrefix = "]]>openui:"

// contentMarker is the marker a regenerated response may write mid-line.
const contentMarker = MessagePrefix + "content"

// Message is a stored response split into its parts (prompt.md §7).
// For lossless storage of arbitrary UTF-8 content and JSON context,
// marshal and unmarshal Message directly with encoding/json. This keeps
// marker text as data and string contexts as strings. Use [ReadMessage]
// and [WriteMessage] only for lang-core's marker format.
type Message struct {
	// Content is the last content section's body, or the whole text when
	// there is no content marker.
	Content string `json:"content"`
	// Context is host data such as the state from [Runtime.Snapshot].
	// [ReadMessage] parses a context section as JSON if possible, otherwise
	// as a [String]. No context and JSON null both give nil.
	Context Value `json:"context"`
	// Attributes holds the content marker's attributes as [String] values,
	// such as library=support@1.2.0. ReadMessage always sets it.
	Attributes *Map `json:"attributes"`
	// End reports an end line after the content: the stream finished.
	End bool `json:"end"`
}

// UnmarshalJSON reads a message as encoding/json writes it, its context
// with [ParseJSON]. Missing attributes read as none.
func (m *Message) UnmarshalJSON(data []byte) error {
	var raw struct {
		Content    string          `json:"content"`
		Context    json.RawMessage `json:"context"`
		Attributes *Map            `json:"attributes"`
		End        bool            `json:"end"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var ctx Value
	if raw.Context != nil {
		var err error
		if ctx, err = ParseJSON(raw.Context); err != nil {
			return err
		}
	}
	if raw.Attributes == nil {
		raw.Attributes = NewMap(0)
	}
	*m = Message{Content: raw.Content, Context: ctx, Attributes: raw.Attributes, End: raw.End}
	return nil
}

// section is one marker's part of a message.
type section struct {
	kind  string
	attrs string
	lines []string
}

// ReadMessage splits a stored message as lang-core's parseMessage does
// (prompt.md §7.3): the last content section wins, and a context section
// or end line before it belongs to an earlier attempt.
//
// Markers are not escaped. A content marker can start a retry even
// mid-line, including inside a JSON string. For arbitrary text, decode a
// [Message] with encoding/json instead.
//
// With streaming set, raw is a stream still arriving: a last line that may
// still grow into a marker is held back, so it never shows as content.
func ReadMessage(raw string, streaming bool) Message {
	if !strings.Contains(raw, "]]>") {
		return Message{Content: readPlain(raw, streaming), Attributes: NewMap(0)}
	}
	text := splitRetries(raw)
	if streaming {
		text = cutRetry(text)
	}
	lines := strings.Split(text, "\n")
	last := lines[len(lines)-1]
	held := streaming && last != "" && (strings.HasPrefix(last, MessagePrefix) || strings.HasPrefix(MessagePrefix, last))
	if held {
		lines = lines[:len(lines)-1]
	}
	sections := []section{{}}
	// The newline (and its \r) before a marker is not part of the body.
	closeBody := func() {
		body := sections[len(sections)-1].lines
		if n := len(body); n > 0 {
			body[n-1] = strings.TrimSuffix(body[n-1], "\r")
		}
	}
	endAt := -1
	for i, line := range lines {
		kind, attrs, ok := parseMarker(strings.TrimSuffix(line, "\r"))
		if !ok {
			s := &sections[len(sections)-1]
			s.lines = append(s.lines, line)
			continue
		}
		closeBody()
		if kind == "end" {
			endAt = len(sections) - 1
			if i == len(lines)-2 && lines[i+1] == "" {
				break
			}
			continue
		}
		sections = append(sections, section{kind: kind, attrs: attrs})
	}
	if held {
		closeBody()
	}
	win, ctx := 0, -1
	for i, s := range sections {
		switch s.kind {
		case "content":
			win = i
		case "context":
			ctx = i
		}
	}
	m := Message{
		Content:    strings.Join(sections[win].lines, "\n"),
		Attributes: readAttributes(sections[win].attrs),
		End:        endAt >= win,
	}
	if ctx > win {
		body := strings.Join(sections[ctx].lines, "\n")
		v, err := ParseJSON([]byte(body))
		if err != nil {
			v = String(body)
		}
		m.Context = v
	}
	return m
}

// readPlain reads a message with no marker: all content, except a streaming
// last line that may still become one.
func readPlain(raw string, streaming bool) string {
	nl := strings.LastIndexByte(raw, '\n')
	last := raw[nl+1:]
	if !streaming || last == "" || !strings.HasPrefix(MessagePrefix, last) {
		return raw
	}
	return strings.TrimSuffix(raw[:max(nl, 0)], "\r")
}

// splitRetries starts each mid-line content marker on its own line: a
// regenerated response is written right after the cut-off text of the
// failed one, and this keeps the last content winning (prompt.md §7.1).
func splitRetries(raw string) string {
	var b strings.Builder
	from := 0
	for i := 0; ; {
		at := strings.Index(raw[i:], contentMarker)
		if at < 0 {
			break
		}
		at += i
		i = at + len(contentMarker)
		if at == 0 || raw[at-1] == '\n' || !markerEnds(raw[i:]) {
			continue
		}
		if b.Len() == 0 {
			b.Grow(len(raw) + 8)
		}
		b.WriteString(raw[from:at])
		b.WriteByte('\n')
		from = at
	}
	if from == 0 {
		return raw
	}
	b.WriteString(raw[from:])
	return b.String()
}

// markerEnds reports what may follow a content marker's kind: "?", a line
// end, or the end of the message.
func markerEnds(rest string) bool {
	return rest == "" || rest[0] == '?' || rest[0] == '\n' || strings.HasPrefix(rest, "\r\n")
}

// cutRetry holds back a mid-line "]]>openui:con…" at the end of a stream,
// which may still become a content marker.
func cutRetry(text string) string {
	at := strings.LastIndex(text, "]]>")
	if at <= 0 || text[at-1] == '\n' {
		return text
	}
	tail := text[at:]
	for i := 3; i < len(tail); i++ {
		if c := tail[i]; (c < 'a' || c > 'z') && c != ':' {
			return text
		}
	}
	if !strings.HasPrefix(contentMarker, tail) {
		return text
	}
	return text[:at]
}

// parseMarker reads a marker line, "]]>openui:kind" with an optional
// "?attributes". As in lang-core's /^\]\]>openui:([a-z]+)(?:\?(.*))?$/, the
// attributes hold no line terminator.
func parseMarker(line string) (kind, attrs string, ok bool) {
	rest, ok := strings.CutPrefix(line, MessagePrefix)
	if !ok {
		return "", "", false
	}
	n := 0
	for n < len(rest) && rest[n] >= 'a' && rest[n] <= 'z' {
		n++
	}
	kind, rest = rest[:n], rest[n:]
	if kind == "" {
		return "", "", false
	}
	if rest == "" {
		return kind, "", true
	}
	if rest[0] != '?' || strings.ContainsAny(rest, "\r\u2028\u2029") {
		return "", "", false
	}
	return kind, rest[1:], true
}

// readAttributes decodes a marker's query string, as URLSearchParams does.
// Empty keys are skipped, and a repeated key keeps its last value.
func readAttributes(query string) *Map {
	attrs := NewMap(0)
	if query == "" {
		return attrs
	}
	for pair := range strings.SplitSeq(query, "&") {
		key, value, _ := strings.Cut(pair, "=")
		if key = decodeComponent(key); key != "" {
			attrs.Set(key, String(decodeComponent(value)))
		}
	}
	return attrs
}

// decodeComponent is decodeURIComponent after "+" becomes a space. Like
// lang-core it returns s unchanged when an escape is malformed or decodes to
// invalid UTF-8.
func decodeComponent(s string) string {
	if !strings.ContainsAny(s, "%+") {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '+':
			out = append(out, ' ')
		case '%':
			n, ok := escapeAt(s, i)
			if !ok {
				return s
			}
			out = append(out, n...)
			i += 3*len(n) - 1
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}

// escapeAt reads the %XX escapes of one UTF-8 character at s[i:].
func escapeAt(s string, i int) ([]byte, bool) {
	first, ok := hexValue(s[i+1:], 2)
	if !ok {
		return nil, false
	}
	var size int
	switch {
	case first < 0x80:
		return []byte{byte(first)}, true
	case first>>5 == 0b110:
		size = 2
	case first>>4 == 0b1110:
		size = 3
	case first>>3 == 0b11110:
		size = 4
	default:
		return nil, false
	}
	b := make([]byte, size)
	b[0] = byte(first)
	for k := 1; k < size; k++ {
		at := i + 3*k
		if at >= len(s) || s[at] != '%' {
			return nil, false
		}
		n, ok := hexValue(s[at+1:], 2)
		if !ok {
			return nil, false
		}
		b[k] = byte(n)
	}
	if !utf8.Valid(b) {
		return nil, false
	}
	return b, true
}

// WriteMessage writes m with its marker lines, as lang-core's buildMessage
// does: the content marker with the attributes as a query string, the
// context as its text when it is a [String] and as JSON otherwise, and an
// end line when m.End is set.
//
// This is not a lossless encoding: marker text in content or context can
// change where [ReadMessage] splits sections, and a [String] context like
// "null" reads back as JSON null. For storage, marshal the [Message]
// directly with encoding/json instead.
func WriteMessage(m Message) string {
	var b strings.Builder
	b.Grow(len(contentMarker) + len(m.Content) + 64)
	b.WriteString(contentMarker)
	i := 0
	for k, v := range m.Attributes.All() {
		if i == 0 {
			b.WriteByte('?')
		} else {
			b.WriteByte('&')
		}
		i++
		encodeComponent(&b, k)
		b.WriteByte('=')
		s, ok := v.(String)
		if !ok {
			s = String(toString(v))
		}
		encodeComponent(&b, string(s))
	}
	b.WriteByte('\n')
	b.WriteString(m.Content)
	if m.Context != nil {
		b.WriteString("\n" + MessagePrefix + "context\n")
		if s, ok := m.Context.(String); ok {
			b.WriteString(string(s))
		} else {
			b.Write(MarshalJSON(m.Context))
		}
	}
	if m.End {
		b.WriteString("\n" + MessagePrefix + "end")
	}
	return b.String()
}

// encodeComponent writes s form-encoded as URLSearchParams writes it:
// letters, digits and -_.* as they are, a space as "+", every other byte as
// %XX.
func encodeComponent(b *strings.Builder, s string) {
	const hex = "0123456789ABCDEF"
	for i := range len(s) {
		switch c := s[i]; {
		case isASCIILetter(c) || isASCIIDigit(c) || c == '-' || c == '_' || c == '.' || c == '*':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
		}
	}
}
