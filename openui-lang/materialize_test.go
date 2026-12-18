package openuilang

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func codes(ps []Problem) []string {
	out := make([]string, len(ps))
	for i := range ps {
		out[i] = ps[i].Code
	}
	return out
}

// A hostile program is cut off at the limits with one problem, however
// its references nest or repeat.
func TestMaterializeLimits(t *testing.T) {
	chain := func(link string, n int) string {
		var b strings.Builder
		b.WriteString("root = Stack(a0)\n")
		for i := range n {
			b.WriteString("a" + strconv.Itoa(i) + " = " + strings.ReplaceAll(link, "NEXT", "a"+strconv.Itoa(i+1)) + "\n")
		}
		b.WriteString("a" + strconv.Itoa(n) + ` = Text("x")`)
		return b.String()
	}
	tests := []struct {
		name, src, code string
	}{
		{"deep", chain("[NEXT]", 400), "too-deep"},
		{"doubling", chain("[NEXT, NEXT]", 50), "too-large"},
	}
	lib := loadFixtureLibrary(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Parse(tt.src, lib)
			n := 0
			for _, c := range codes(p.Errors) {
				if c == tt.code {
					n++
				}
			}
			if n != 1 {
				t.Errorf("errors = %v, want one %s", codes(p.Errors), tt.code)
			}
		})
	}
}

func TestMaterializeSharedStatement(t *testing.T) {
	lib := loadFixtureLibrary(t)
	tests := []struct {
		name, src string
		errors    int
		statement string
	}{
		// A statement used twice reports its problems once.
		{"reported once", "root = Stack([m, m, Text(\"x\")])\nm = Metric(\"a\")", 1, ""},
		// An alias names the element it renders.
		{"alias", "root = Stack([b])\nb = a\na = Text(\"x\")", 0, "b"},
		{"direct", "root = Stack([a])\na = Text(\"x\")", 0, "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Parse(tt.src, lib)
			if len(p.Errors) != tt.errors {
				t.Errorf("errors = %v, want %d", codes(p.Errors), tt.errors)
			}
			if tt.statement == "" {
				return
			}
			children, _ := p.Root.Prop("children").(List)
			if len(children) != 1 || children[0].(*Element).Statement != tt.statement {
				t.Errorf("children = %s", MarshalJSON(children))
			}
		})
	}
}

// Library calls are checked at parse time when their args are literal: an
// invalid function call is null, an invalid action an empty plan.
func TestMaterializeLibraryCalls(t *testing.T) {
	lib := loadFixtureLibrary(t)
	tests := []struct {
		src    string
		errors []string
		root   string
	}{
		{
			`root = Stack([Text(@Upper(5))])`,
			[]string{"type-mismatch"},
			`{"children":[{"props":{},"type":"Text"}]}`,
		},
		{
			`root = Stack([Button("b", @CopyToClipboard(5))])`,
			[]string{"type-mismatch"},
			`{"children":[{"props":{"action":{"actions":[]},"label":"b"},"type":"Button"}]}`,
		},
		{
			`root = Stack([Text(@Upper("a", "b"))])`,
			[]string{"excess-args"},
			`{"children":[{"props":{"text":"A"},"type":"Text"}]}`,
		},
		{
			`root = Stack([Text(@Nope(1))])`,
			[]string{"unknown-function", "null-required"},
			`{"children":[]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			p := Parse(tt.src, lib)
			if got := strings.Join(codes(p.Errors), ","); got != strings.Join(tt.errors, ",") {
				t.Errorf("errors = %s, want %v", got, tt.errors)
			}
			sum, _ := fixtureSummary(p, lib)
			got := jsonText(t, sum["root"].(map[string]any)["props"])
			if got != tt.root {
				t.Errorf("root props = %s, want %s", got, tt.root)
			}
		})
	}
}

// jsonText is v as JSON, object keys sorted.
func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
