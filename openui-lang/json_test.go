package openuilang

import (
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
