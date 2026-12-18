package openuilang

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestParseJSONKeepsKeyOrder(t *testing.T) {
	v, err := ParseJSON([]byte(`{"z": 1, "a": [true, null, "x"], "m": {"b": 2.5, "a": -0}}`))
	if err != nil {
		t.Fatal(err)
	}
	m := v.(*Map)
	if got := strings.Join(m.Keys(), ","); got != "z,a,m" {
		t.Errorf("keys = %s", got)
	}
	if got := string(MarshalJSON(v)); got != `{"z":1,"a":[true,null,"x"],"m":{"b":2.5,"a":0}}` {
		t.Errorf("round trip = %s", got)
	}
}

func TestParseJSONRejects(t *testing.T) {
	for _, in := range []string{``, `{`, `[1,]`, `1 2`, `{"a" 1}`, strings.Repeat("[", maxJSONDepth+2) + strings.Repeat("]", maxJSONDepth+2)} {
		if _, err := ParseJSON([]byte(in)); err == nil {
			t.Errorf("ParseJSON(%.20q) succeeded", in)
		}
	}
}

func TestMarshalJSONMatchesJSONStringify(t *testing.T) {
	props := NewMap(2)
	props.Set("text", String("<b>&\u2028\"\x01\n"))
	props.Set("value", Binding("$q"))
	for _, tc := range []struct {
		in   Value
		want string
	}{
		{Number(1e21), `1e+21`},
		{Number(0.1), `0.1`},
		{List{Number(nanValue()), nil}, `[null,null]`},
		{&Element{Name: "Text", Props: props}, `{"type":"Text","props":{"text":"<b>&` + "\u2028" + `\"\u0001\n","value":{"$binding":"$q"}}}`},
		{&Plan{steps: []step{openURLStep{"x"}}}, `{"steps":1}`},
		{exprValue{stateNode{"$x"}}, `null`},
		// Typed nils, such as Tree's root when nothing renders.
		{(*Element)(nil), `null`},
		{(*Map)(nil), `null`},
		{(*Plan)(nil), `null`},
		{List{(*Element)(nil), (*Map)(nil)}, `[null,null]`},
	} {
		if got := string(MarshalJSON(tc.in)); got != tc.want {
			t.Errorf("MarshalJSON = %s, want %s", got, tc.want)
		}
	}
}

func TestFromGo(t *testing.T) {
	type row struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	v, err := FromGo(map[string]any{"b": []row{{1, "x"}}, "a": int64(3), "c": uint8(2)})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(MarshalJSON(v)); got != `{"a":3,"b":[{"id":1,"name":"x"}],"c":2}` {
		t.Errorf("FromGo = %s", got)
	}
}

func nanValue() float64 {
	zero := 0.0
	return zero / zero
}

// Array-index keys go first in numeric order however they are written,
// the others after them as written; a repeated key keeps its first place.
func TestParseJSONOrdersIndexKeys(t *testing.T) {
	v, err := ParseJSON([]byte(`{"b": 1, "10": 2, "a": 3, "2": 4, "01": 5, "b": 6, "4294967295": 7, "0": 8}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(MarshalJSON(v)), `{"0":8,"2":4,"10":2,"b":6,"a":3,"01":5,"4294967295":7}`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	m := v.(*Map)
	m.Set("1", Bool(true))
	if got := strings.Join(m.Keys(), ","); got != "0,1,2,10,b,a,01,4294967295" {
		t.Errorf("keys after Set = %s", got)
	}
}

// An object of index keys in descending order reads in n log n: Set's
// sorted insert made it quadratic.
func BenchmarkParseJSONDescendingIndexKeys(b *testing.B) {
	var src strings.Builder
	src.WriteByte('{')
	for i := 80_000; i > 0; i-- {
		if i < 80_000 {
			src.WriteByte(',')
		}
		src.WriteString(`"` + strconv.Itoa(i) + `":1`)
	}
	src.WriteByte('}')
	data := []byte(src.String())
	for b.Loop() {
		if _, err := ParseJSON(data); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMapUnmarshalJSON(t *testing.T) {
	var m Map
	if err := json.Unmarshal([]byte(`{"z": 1, "2": [true], "a": {"b": null}}`), &m); err != nil {
		t.Fatal(err)
	}
	if got := string(MarshalJSON(&m)); got != `{"2":[true],"z":1,"a":{"b":null}}` {
		t.Errorf("got %s", got)
	}
	if err := json.Unmarshal([]byte(`[1]`), &m); err == nil {
		t.Error("a list read as an object")
	}
}
