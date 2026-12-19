package openuilang

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestReadMessage checks prompt.md §7.3; each want is what lang-core's
// parseMessage gives.
func TestReadMessage(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		streaming bool
		content   string
		context   string // JSON of the context, "" for none
		attrs     string // JSON of the attributes
		end       bool
	}{
		{name: "plain", raw: "root = Stack([])", streaming: true, content: "root = Stack([])"},
		{name: "plain holds a cut marker", raw: "root = Stack([])\n]]>open", streaming: true, content: "root = Stack([])"},
		{name: "plain holds after CRLF", raw: "a\r\n]]>op", streaming: true, content: "a"},
		{name: "plain cut marker alone", raw: "]]>o", streaming: true, content: ""},
		{name: "plain cut marker when complete", raw: "a\n]]>o", content: "a\n]]>o"},
		{name: "text with ]]>", raw: "text with ]]> inside", streaming: true, content: "text with ]]> inside"},
		{name: "retry mid-line", raw: "first]]>openui:content\nsecond", content: "second"},
		{
			name: "retry with attributes", raw: "first]]>openui:content?x=1\nsecond\n]]>openui:end",
			content: "second", attrs: `{"x":"1"}`, end: true,
		},
		{name: "mid-line marker of another kind", raw: "x]]>openui:contentx\ny", content: "x]]>openui:contentx\ny"},
		{
			name:    "context and end of an earlier attempt",
			raw:     "]]>openui:content\nold\n]]>openui:context\n{\"a\":1}\n]]>openui:end\n]]>openui:content\nnew",
			content: "new",
		},
		{name: "streaming holds a mid-line retry", raw: "]]>openui:content\nabc]]>openui:con", streaming: true, content: "abc"},
		{name: "complete keeps it", raw: "]]>openui:content\nabc]]>openui:con", content: "abc]]>openui:con"},
		{name: "streaming holds a cut marker line", raw: "]]>openui:content\nabc\n]]>openui:co", streaming: true, content: "abc"},
		{name: "streaming holds a bare prefix", raw: "]]>openui:content\nbody\n]]>openui:", streaming: true, content: "body"},
		{name: "text after end", raw: "]]>openui:content\nabc\n]]>openui:end\nafter", content: "abc\nafter", end: true},
		{name: "end with a final newline", raw: "]]>openui:content\nabc\n]]>openui:end\n", content: "abc", end: true},
		{
			name: "CRLF and a text context", raw: "]]>openui:content\r\nabc\r\n]]>openui:context\r\nnot json\r\n]]>openui:end\r\n",
			content: "abc", context: `"not json"`, end: true,
		},
		{
			name:    "attributes, unknown kinds and a JSON string context",
			raw:     "pre\n]]>openui:content?library=a%40b&k=v+w&bad=%E0%A4%A&&=x&flag&k=last\nbody\n]]>openui:weird\nhidden\n]]>openui:context\n\"str\"",
			content: "body", context: `"str"`, attrs: `{"library":"a@b","k":"last","bad":"%E0%A4%A","flag":""}`,
		},
		{name: "malformed escape keeps plus", raw: "]]>openui:content?a=x+%ZZ&b=%C3%A9+%2B\nbody", content: "body", attrs: `{"a":"x+%ZZ","b":"é +"}`},
		{name: "overlong UTF-8 escape", raw: "]]>openui:content?a=%C0%80\nbody", content: "body", attrs: `{"a":"%C0%80"}`},
		{name: "line separator in attributes", raw: "]]>openui:content?a=\u2028\nbody", content: "]]>openui:content?a=\u2028\nbody"},
		{name: "upper-case kind", raw: "]]>openui:Content\nbody", content: "]]>openui:Content\nbody"},
		{name: "context before content", raw: "]]>openui:context\n{\"a\":1}\n]]>openui:content\nbody", content: "body"},
		{name: "null context", raw: "]]>openui:content\nbody\n]]>openui:context\nnull", content: "body"},
		{name: "context after end", raw: "]]>openui:content\nbody\n]]>openui:end\n]]>openui:context\n1", content: "body", context: "1", end: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := ReadMessage(tt.raw, tt.streaming)
			if m.Content != tt.content {
				t.Errorf("Content = %q, want %q", m.Content, tt.content)
			}
			if got := contextJSON(m.Context); got != tt.context {
				t.Errorf("Context = %s, want %s", got, tt.context)
			}
			wantAttrs := tt.attrs
			if wantAttrs == "" {
				wantAttrs = "{}"
			}
			if got := string(MarshalJSON(m.Attributes)); got != wantAttrs {
				t.Errorf("Attributes = %s, want %s", got, wantAttrs)
			}
			if m.End != tt.end {
				t.Errorf("End = %v, want %v", m.End, tt.end)
			}
		})
	}
}

func contextJSON(v Value) string {
	if v == nil {
		return ""
	}
	return string(MarshalJSON(v))
}

// TestReadMessageStream feeds a stored message one byte at a time: no
// prefix of it may show marker text as content.
func TestReadMessageStream(t *testing.T) {
	body := "root = Stack([a])\na = Text(\"hi\")\n"
	raw := "]]>openui:content?library=my-lib%401\n" + body + "]]>openui:context\n{\"n\":1}\n]]>openui:end"
	for i := range len(raw) + 1 {
		m := ReadMessage(raw[:i], true)
		if strings.Contains(m.Content, "]]>") || strings.Contains(m.Content, "openui:") {
			t.Fatalf("prefix %q shows %q", raw[:i], m.Content)
		}
		// The newline before a marker shows until the marker line starts.
		if !strings.HasPrefix(body, m.Content) {
			t.Fatalf("prefix %q: content %q", raw[:i], m.Content)
		}
	}
	// While streaming, even a whole end line is held: it may grow.
	if ReadMessage(raw, true).End {
		t.Error("streaming read saw the end line")
	}
	m := ReadMessage(raw, false)
	if m.Content != "root = Stack([a])\na = Text(\"hi\")" || contextJSON(m.Context) != `{"n":1}` || !m.End {
		t.Errorf("final read = %+v", m)
	}
}

func TestWriteMessage(t *testing.T) {
	attrs := NewMap(2)
	attrs.Set("library", String("my-lib@1"))
	attrs.Set("a b", String("c~d!*'()é"))
	m := Message{
		Content:    "root = Stack([])",
		Context:    jsonValue(t, `{"state":{"$tab":"a"}}`),
		Attributes: attrs,
		End:        true,
	}
	text := WriteMessage(m)
	want := "]]>openui:content?library=my-lib%401&a+b=c%7Ed%21*%27%28%29%C3%A9\nroot = Stack([])\n" +
		"]]>openui:context\n{\"state\":{\"$tab\":\"a\"}}\n]]>openui:end"
	if text != want {
		t.Fatalf("WriteMessage = %q\nwant %q", text, want)
	}
	back := ReadMessage(text, false)
	if back.Content != m.Content || !Equal(back.Context, m.Context) || !Equal(back.Attributes, attrs) || !back.End {
		t.Errorf("round trip = %+v", back)
	}

	if got := WriteMessage(Message{Content: "x", Context: String("raw")}); got != "]]>openui:content\nx\n]]>openui:context\nraw" {
		t.Errorf("text context = %q", got)
	}
	if got := WriteMessage(Message{Content: "x"}); got != "]]>openui:content\nx" {
		t.Errorf("bare = %q", got)
	}
}

// A Message written by encoding/json reads back the same.
func TestMessageJSONRoundTrip(t *testing.T) {
	attrs := NewMap(1)
	attrs.Set("library", String("support@1.2.0"))
	for _, m := range []Message{
		{Content: "root = Stack([])", Context: jsonValue(t, `{"state":{"$tab":"a"},"n":[1,null]}`), Attributes: attrs, End: true},
		{
			Content:    "first]]>openui:content?x=1\nsecond\n]]>openui:end",
			Context:    jsonValue(t, `{"$note":"typed ]]>openui:content?library=other","$text":"null"}`),
			Attributes: attrs,
		},
		{Content: "a\n]]>openui:context\nb", Context: String("null"), Attributes: attrs, End: true},
		{Content: "x", Context: String(`{"n":1}`), Attributes: attrs},
		{Content: "x", Context: String("raw"), Attributes: NewMap(0)},
		{Content: "", Attributes: NewMap(0)},
	} {
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var back Message
		if err := json.Unmarshal(data, &back); err != nil {
			t.Fatalf("Unmarshal(%s): %v", data, err)
		}
		if back.Content != m.Content || !Equal(back.Context, m.Context) || !Equal(back.Attributes, m.Attributes) || back.End != m.End {
			t.Errorf("%s read back as %+v", data, back)
		}
	}
}
