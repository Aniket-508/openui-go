package openuilang

import (
	"path/filepath"
	"slices"
	"testing"
)

// The expected values below are what lang-core 1.3 returns under Node 22
// (V8, ICU 78) for the same call.
func TestCallBuiltin(t *testing.T) {
	tests := []struct {
		name string
		args string // the named args as a JSON object
		want string // JSON
	}{
		{"Count", `{"array": [1, 2, 3]}`, `3`},
		{"Count", `{"array": "abc"}`, `0`},
		{"Count", `{}`, `0`},
		{"First", `{"array": []}`, `null`},
		{"First", `{"array": [null, 1]}`, `null`},
		{"First", `{"array": "x"}`, `null`},
		{"Last", `{"array": [1, 2]}`, `2`},
		// toNumber: "2" → 2, true → 1, null and "x" → 0, " 3 " → 3, "0x10" → 16.
		{"Sum", `{"numbers": [1, "2", true, null, "x", " 3 ", "0x10"]}`, `23`},
		{"Sum", `{"numbers": 5}`, `0`},
		{"Avg", `{"numbers": [0.1, 0.2]}`, `0.15000000000000002`},
		{"Avg", `{"numbers": []}`, `0`},
		{"Min", `{"numbers": [3, "1", 2]}`, `1`},
		{"Min", `{"numbers": []}`, `0`},
		{"Max", `{"numbers": ["a", -1]}`, `0`},
		{"Max", `{"numbers": [-5, "-2", false]}`, `0`},

		{"Sort", `{"array": "x", "field": ""}`, `"x"`},
		{"Sort", `{"array": null}`, `null`},
		{"Sort", `{"array": ["b", "a"], "field": "", "direction": "DESC"}`, `["a", "b"]`},
		{"Sort", `{"array": ["b", 0, "a", 5], "field": "", "direction": "desc"}`, `["b", "a", 5, 0]`},
		// " " and "Infinity" read as numbers; "" does not.
		{"Sort", `{"array": [" ", "-1", 2, "1e1", "Infinity"], "field": ""}`, `["-1", " ", 2, "1e1", "Infinity"]`},
		// null sorts as the text "", which precedes every other text.
		{"Sort", `{"array": [3, null, 1, "", "a"], "field": ""}`, `[null, "", 1, 3, "a"]`},
		// The mixed rule is not an order: "2" < "10" by number, "10" < "1a"
		// and "1a" < "2" by text. V8's insertion sort keeps the input here.
		{"Sort", `{"array": ["2", "10", "1a"], "field": ""}`, `["2", "10", "1a"]`},
		{"Sort", `{"array": ["10", "2", "1a", "b", 1], "field": "", "direction": "desc"}`, `["b", "10", "2", "1a", 1]`},
		// V8 finds "9" < "10" and "100==" < "9": the input is one descending
		// run, which it reverses. Goja's sort.Stable gives ["9", "10", "100=="].
		{"Sort", `{"array": ["10", "9", "100=="], "field": ""}`, `["100==", "9", "10"]`},
		{"Sort", `{"array": ["10", "9", "10// x"], "field": ""}`, `["10// x", "9", "10"]`},
		{"Sort", `{"array": ["ccc", "a", "bb"], "field": "length"}`, `["a", "bb", "ccc"]`},
		{"Sort", `{"array": ["bb", "a", "ccc"], "field": "0"}`, `["a", "bb", "ccc"]`},
		{"Sort", `{"array": [[2, 1], [1, 9]], "field": "0"}`, `[[1, 9], [2, 1]]`},
		{"Sort", `{"array": [{"a": {"b": 2}}, {"a": {"b": 1}}, {"a": null}], "field": "a.b"}`, `[{"a": null}, {"a": {"b": 1}}, {"a": {"b": 2}}]`},
		{"Sort", `{"array": ["éclair", "Eclair", "eclair", "ecla"], "field": ""}`, `["ecla", "eclair", "Eclair", "éclair"]`},
		{"Sort", `{"array": ["a", "a b", "a-b", "ab", "aB", "a_b"], "field": ""}`, `["a", "a b", "a_b", "a-b", "ab", "aB"]`},
		// Stable: equal keys keep their order.
		{
			"Sort", `{"array": [{"k": 1, "i": 0}, {"k": 0, "i": 1}, {"k": 1, "i": 2}, {"k": 0, "i": 3}], "field": "k", "direction": "desc"}`,
			`[{"k": 1, "i": 0}, {"k": 1, "i": 2}, {"k": 0, "i": 1}, {"k": 0, "i": 3}]`,
		},

		{"Filter", `{"array": "x", "field": "", "operator": "==", "value": 1}`, `[]`},
		{"Filter", `{"array": [1, "1", 2, null], "field": "", "operator": "==", "value": "1"}`, `[1, "1"]`},
		{"Filter", `{"array": [null, 0, "", false], "field": "", "operator": "==", "value": null}`, `[null]`},
		{"Filter", `{"array": [{"n": 1}, {"n": "2"}, {"m": 3}], "field": "n", "operator": "!=", "value": null}`, `[{"n": 1}, {"n": "2"}]`},
		{"Filter", `{"array": [5, "12", "x", 1], "field": "", "operator": "contains", "value": 1}`, `["12", 1]`},
		{"Filter", `{"array": ["Apple", "apple"], "field": "", "operator": "contains", "value": ""}`, `["Apple", "apple"]`},
		{"Filter", `{"array": [{"a": {"b": 3}}, {"a": {"b": 1}}], "field": "a.b", "operator": ">=", "value": "2"}`, `[{"a": {"b": 3}}]`},
		{"Filter", `{"array": [{"n": 1}, {"n": 2}], "field": "n.length", "operator": "==", "value": null}`, `[{"n": 1}, {"n": 2}]`},
		{"Filter", `{"array": [1, 2, 3], "field": "", "operator": "<"}`, `[]`},
		{"Filter", `{"array": [-1, 2], "field": "", "operator": "<", "value": "x"}`, `[-1]`},
		{"Filter", `{"array": [1, 2], "field": "", "operator": "~", "value": 1}`, `[]`},
		{"Filter", `{"array": [1, 1], "field": ""}`, `[]`},

		{"Round", `{"number": 2.5}`, `3`},
		{"Round", `{"number": -2.5}`, `-2`},
		{"Round", `{"number": 1.005, "decimals": 2}`, `1`},
		{"Round", `{"number": [1.25, [2.35, "x"]], "decimals": 1}`, `[1.3, [2.4, 0]]`},
		{"Round", `{"number": "3.7"}`, `4`},
		{"Round", `{"number": null}`, `0`},
		{"Round", `{"number": 1234.5, "decimals": -2}`, `1200`},
		{"Abs", `{"number": [-1, "-2", [-3, true]]}`, `[1, 2, [3, 1]]`},
		{"Floor", `{"number": -1.5}`, `-2`},
		{"Ceil", `{"number": [[1.1], -0.5]}`, `[[2], 0]`},
	}
	for _, tt := range tests {
		t.Run(tt.name+tt.args, func(t *testing.T) {
			args := mustParse(t, tt.args).(*Map)
			got, ok := callBuiltin(tt.name, args)
			if !ok {
				t.Fatalf("callBuiltin(%q) not handled", tt.name)
			}
			if want := mustParse(t, tt.want); !Equal(got, want) {
				t.Errorf("got %s, want %s", MarshalJSON(got), MarshalJSON(want))
			}
		})
	}
}

func TestCallBuiltinNotEager(t *testing.T) {
	for _, name := range []string{"Each", "Run", "Set", "Upper", "count", ""} {
		if v, ok := callBuiltin(name, NewMap(0)); ok {
			t.Errorf("callBuiltin(%q) = %v, want not handled", name, v)
		}
	}
}

// TestSortDescKeepsEqualKeys sorts an element and nulls, whose keys both
// read undefined and so compare equal, descending. Negating the 0 gives -0,
// which is not less than 0, so the sort stays stable as in V8. Goja counts
// -0 as less and moves the element after the nulls.
func TestSortDescKeepsEqualKeys(t *testing.T) {
	row := func(n int) Value {
		m := NewMap(1)
		m.Set("n", Number(n))
		return m
	}
	tag := &Element{Name: "Tag", Props: NewMap(0)}
	args := builtinArgs("array", List{row(1), row(3), tag, nil, row(2), nil}, "field", String("n"), "direction", String("desc"))
	got, _ := callBuiltin("Sort", args)
	want := List{row(3), row(2), row(1), tag, nil, nil}
	if !Equal(got, want) {
		t.Errorf("got %s, want %s", MarshalJSON(got), MarshalJSON(want))
	}
}

// TestElementFields checks that field paths and member access read null on
// a component instance (spec §3.1). lang-core diverges here: it reads the
// fields of its ElementNode (type, typeName, props, partial), an
// implementation detail.
func TestElementFields(t *testing.T) {
	el := func(name, text string) *Element {
		props := NewMap(1)
		props.Set("text", String(text))
		return &Element{Name: name, Props: props}
	}
	b, a, x := el("Tag", "b"), el("Tag", "a"), el("Text", "a")
	tests := []struct {
		name string
		args *Map
		want Value
	}{
		// Every key is null, so the sort is stable.
		{"Sort", builtinArgs("array", List{b, a}, "field", String("props.text")), List{b, a}},
		{"Sort", builtinArgs("array", List{b, a}, "field", String("props.text"), "direction", String("desc")), List{b, a}},
		{"Filter", builtinArgs("array", List{b, x}, "field", String("typeName"), "operator", String("=="), "value", String("Tag")), List{}},
		{"Filter", builtinArgs("array", List{b, x}, "field", String("type"), "operator", String("=="), "value", nil), List{b, x}},
		{"Filter", builtinArgs("array", List{b}, "field", String("props.text"), "operator", String("!="), "value", nil), List{}},
	}
	for _, tt := range tests {
		got, _ := callBuiltin(tt.name, tt.args)
		if !Equal(got, tt.want) {
			t.Errorf("%s(%s) = %s, want %s", tt.name, MarshalJSON(tt.args), MarshalJSON(got), MarshalJSON(tt.want))
		}
	}
	for _, tt := range []struct {
		expr      string
		got, want Value
	}{
		{"t.typeName", member(b, "typeName"), nil},
		{"t.props", member(b, "props"), nil},
		{`t["type"]`, index(b, String("type")), nil},
		{"[t, x].typeName", member(List{b, x}, "typeName"), List{nil, nil}},
	} {
		if !Equal(tt.got, tt.want) {
			t.Errorf("%s = %s, want %s", tt.expr, MarshalJSON(tt.got), MarshalJSON(tt.want))
		}
	}
}

// builtinArgs builds named args from key, value pairs.
func builtinArgs(kv ...any) *Map {
	m := NewMap(len(kv) / 2)
	for i := 0; i < len(kv); i += 2 {
		v, _ := kv[i+1].(Value)
		m.Set(kv[i].(string), v)
	}
	return m
}

// TestSortLocaleFixture runs the @Sort calls of fixture
// evaluation/008-builtin-sort-locale and compares with its expected values.
func TestSortLocaleFixture(t *testing.T) {
	expected := readJSON(t, filepath.Join("testdata", "fixtures", "1.0", "evaluation", "008-builtin-sort-locale", "expected.json"))
	want := expected
	for _, key := range []string{"root", "props", "children", "0", "props", "columns", "0", "props", "data"} {
		want = property(want, key)
	}
	calls := []string{
		`{"array": ["b", "B", "a", "é", "Z"], "field": ""}`,
		`{"array": ["10", "9", "100"], "field": ""}`,
		`{"array": [{"n": 1, "id": "a"}, {"n": 3, "id": "b"}, {"n": 2, "id": "c"}], "field": "n", "direction": "desc"}`,
		`{"array": "x", "field": ""}`,
		`{"array": [{"k": "b"}, {"k": null}, {"k": "a"}], "field": "k"}`,
	}
	got := List{}
	for _, c := range calls {
		v, _ := callBuiltin("Sort", mustParse(t, c).(*Map))
		got = append(got, v)
	}
	if !Equal(got, want) {
		t.Errorf("got %s, want %s", MarshalJSON(got), MarshalJSON(want))
	}
}

// The expected signs are String.prototype.localeCompare's under V8.
func TestCollate(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"x", "", 1},
		{"a", "A", -1},
		{"A", "b", -1},
		{"B", "é", -1},
		{"é", "Z", -1},
		{"10", "9", -1},
		{"a1", "a01", 1},
		{"9", "a", -1},
		// Spaces, then punctuation, symbols, currency, digits, letters.
		{"a b", "ab", -1},
		{"a-b", "ab", -1},
		{"_", "-", -1},
		{"~", "$", -1},
		{"$", "0", -1},
		{" ", "\u00a0", -1},
		{"\u2018", "'", 1},
		{"\u2026", "...", 1},
		// Canonical equivalence, including the order of marks.
		{"e\u0301", "é", 0},
		{"a\u0323\u0302", "ậ", 0},
		{"a\u0302\u0323", "ậ", 0},
		// Ignorable characters.
		{"a", "a\u200b", 0},
		{"a\u00ad", "a", 0},
		{"a\u0001b", "ab", 0},
		// Accents weigh less than letters, case less than accents.
		{"résumé", "resume", 1},
		{"resume", "Résumé", -1},
		{"côte", "coté", 1},
		{"Ångström", "Angstrom", 1},
		{"İstanbul", "Istanbul", 1},
		{"Việt", "Viet", 1},
		{"\u0218", "\u015e", 1},
		// Special letters.
		{"æ", "ae", 1},
		{"æ", "af", -1},
		{"Ærø", "Aero", 1},
		{"ß", "ss", 1},
		{"ß", "st", -1},
		{"Straße", "Strasse", 1},
		{"ø", "o", 1},
		{"ø", "ō", -1},
		{"Øre", "Ore", 1},
		{"đ", "ð", -1},
		{"Łódź", "Lodz", 1},
		{"ı", "i", 1},
		{"ı", "j", -1},
		{"ĳ", "Ij", -1},
		{"Ĳ", "IJ", 1},
		{"ŀ", "l·", 0},
		{"Ŀ", "L·", 0},
		{"col·lecció", "collecció", 1},
		{"1", "¹", -1},
		{"½", "1⁄2", 1},
		// Outside the Latin scope: symbols before digits, other scripts after
		// Latin, digits of any script by value.
		{"😀", "~", 1},
		{"😀", "¤", -1},
		{"α", "þ", 1},
		{"б", "Б", -1},
		{"Б", "в", -1},
		{"٣", "3", 0},
	}
	for _, tt := range tests {
		if got := collate(tt.a, tt.b); got != tt.want {
			t.Errorf("collate(%+q, %+q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := collate(tt.b, tt.a); got != -tt.want {
			t.Errorf("collate(%+q, %+q) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}

// TestJSSortInconsistent checks jsSort against V8 on comparators that are
// not an order, where only V8's exact algorithm gives V8's result.
func TestJSSortInconsistent(t *testing.T) {
	// less(x, y) for x, y in 0..n-1 from a fixed random table.
	random := func(x, y int) bool {
		h := uint32(x)*0x9E3779B1 ^ uint32(y)*0x85EBCA77
		h ^= h >> 15
		h *= 0x2C1B3C6D
		h ^= h >> 12
		return h%3 == 0
	}
	tests := []struct {
		n    int
		want []int // from [...Array(n).keys()].sort((x, y) => random(x, y) ? -1 : 1)
	}{
		{8, v8RandomSort8},
		{70, v8RandomSort70},
	}
	for _, tt := range tests {
		got := make([]int, tt.n)
		for i := range got {
			got[i] = i
		}
		jsSort(got, random)
		if !slices.Equal(got, tt.want) {
			t.Errorf("n=%d: got %v, want %v", tt.n, got, tt.want)
		}
	}
}

func mustParse(t *testing.T, s string) Value {
	t.Helper()
	v, err := ParseJSON([]byte(s))
	if err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

var (
	v8RandomSort8  = []int{0, 2, 4, 1, 5, 3, 7, 6}
	v8RandomSort70 = []int{
		0, 38, 12, 33, 2, 49, 4, 9, 37, 46, 44, 42, 23, 60, 36, 51, 35, 30, 32, 39, 1, 10, 43, 20, 21, 69, 17, 15, 28, 34,
		5, 40, 3, 41, 11, 45, 7, 31, 6, 8, 67, 54, 47, 26, 58, 50, 24, 48, 27, 16, 14, 55, 56, 13, 52, 22, 68, 29, 18, 25,
		61, 57, 64, 53, 65, 62, 66, 59, 19, 63,
	}
)
