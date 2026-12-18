package openuilang

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSystemPromptGolden compares Library.SystemPrompt with the output of
// lang-core's generateSystemPrompt for the fixture library and the option
// sets in testdata/prompt/cases.json. Each golden file was written by
// lang-core.
func TestSystemPromptGolden(t *testing.T) {
	library := readJSON(t, filepath.Join("testdata", "fixtures", "1.0", "library.json")).(*Map)
	cases, ok := readJSON(t, filepath.Join("testdata", "prompt", "cases.json")).(List)
	if !ok || len(cases) == 0 {
		t.Fatal("cases.json: want a non-empty list")
	}
	for _, c := range cases {
		name := toString(mustGet(c, "name"))
		t.Run(name, func(t *testing.T) {
			spec := library.Clone()
			if patch, ok := mustGet(c, "libraryPatch").(*Map); ok {
				for k, v := range patch.All() {
					spec.Set(k, v)
				}
			}
			want, err := os.ReadFile(filepath.Join("testdata", "prompt", name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			lib, err := NewLibrary(spec)
			if err != nil {
				t.Fatal(err)
			}
			got := lib.SystemPrompt(promptOptions(t, mustGet(c, "options")))
			if got != string(want) {
				t.Errorf("prompt differs from lang-core at line %d:\n got: %q\nwant: %q",
					diffLine(got, string(want)), lineAt(got, diffLine(got, string(want))), lineAt(string(want), diffLine(got, string(want))))
			}
		})
	}
}

// promptOptions reads lang-core's SystemPromptOptions JSON.
func promptOptions(t *testing.T, v Value) PromptOptions {
	t.Helper()
	m, _ := v.(*Map)
	var opts PromptOptions
	for k, v := range m.All() {
		switch k {
		case "tools":
			for _, tool := range v.(List) {
				if name, ok := tool.(String); ok {
					opts.ToolNames = append(opts.ToolNames, string(name))
					continue
				}
				desc, _ := mustGet(tool, "description").(String)
				opts.Tools = append(opts.Tools, Tool{
					Name:         toString(mustGet(tool, "name")),
					Description:  string(desc),
					InputSchema:  mustGet(tool, "inputSchema"),
					OutputSchema: mustGet(tool, "outputSchema"),
				})
			}
		case "toolCalls":
			opts.ToolCalls = flag(v)
		case "bindings":
			opts.Bindings = flag(v)
		case "builtinFunctions":
			opts.BuiltinFunctions = flag(v)
		case "editMode":
			opts.EditMode = bool(v.(Bool))
		case "inlineMode":
			opts.InlineMode = bool(v.(Bool))
		case "preamble":
			opts.Preamble = string(v.(String))
		case "examples":
			opts.Examples = strs(v)
		case "toolExamples":
			opts.ToolExamples = strs(v)
		case "additionalRules":
			opts.AdditionalRules = strs(v)
		default:
			t.Fatalf("unknown option %q", k)
		}
	}
	return opts
}

func TestBuildPromptFlags(t *testing.T) {
	library := readJSON(t, filepath.Join("testdata", "fixtures", "1.0", "library.json"))
	on, off := true, false
	tests := []struct {
		name      string
		opts      PromptOptions
		contains  []string
		forbidden []string
	}{
		{
			name:      "plain prompt teaches no state or tools",
			forbidden: []string{"## Query", "@Set(", "@Run(", "$varName", "## Interactive Filters"},
			contains:  []string{"## Built-in Functions\n\n@Upper(text: string) → string — The text in upper case\n"},
		},
		{
			name:      "tool names turn tool calls and bindings on",
			opts:      PromptOptions{ToolNames: []string{"search"}},
			contains:  []string{"## Query — Live Data Fetching", "- @Run(ref: Query | Mutation)", "- @Set(variable: $variable", "## Interactive Filters", "- search\n"},
			forbidden: []string{"### Default values"},
		},
		{
			name:      "bindings without tool calls skip @Run",
			opts:      PromptOptions{Bindings: &on},
			contains:  []string{"- @Reset(variable: $variable)", "3. Every $binding appears"},
			forbidden: []string{"@Run(ref", "## Query"},
		},
		{
			name:      "tool calls with bindings off",
			opts:      PromptOptions{ToolCalls: &on, Bindings: &off, BuiltinFunctions: &off},
			contains:  []string{"## Built-in Functions\n\n@Upper(text: string)", "3. Every Query result is referenced"},
			forbidden: []string{"@Set(", "## Interactive Filters", "@Count(array"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildPrompt(library, tt.opts)
			for _, s := range tt.contains {
				if !strings.Contains(got, s) {
					t.Errorf("missing %q", s)
				}
			}
			for _, s := range tt.forbidden {
				if strings.Contains(got, s) {
					t.Errorf("unexpected %q", s)
				}
			}
		})
	}
}

func TestMapUsesJSPropertyOrder(t *testing.T) {
	m := NewMap(0)
	for _, k := range []string{"b", "10", "a", "2", "01", "4294967295", "4294967294", "-1", "0"} {
		m.Set(k, nil)
	}
	got := strings.Join(m.Keys(), ",")
	want := "0,2,10,4294967294,b,a,01,4294967295,-1"
	if got != want {
		t.Errorf("keys = %s, want %s", got, want)
	}
}

func readJSON(t *testing.T, path string) Value {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ParseJSON(data)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return v
}

func mustGet(v Value, key string) Value {
	got, _ := specField(v, key)
	return got
}

func flag(v Value) *bool {
	b := bool(v.(Bool))
	return &b
}

func strs(v Value) []string {
	var out []string
	for _, s := range v.(List) {
		out = append(out, string(s.(String)))
	}
	return out
}

func diffLine(a, b string) int {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range min(len(al), len(bl)) {
		if al[i] != bl[i] {
			return i
		}
	}
	return min(len(al), len(bl))
}

func lineAt(s string, i int) string {
	lines := strings.Split(s, "\n")
	if i < len(lines) {
		return lines[i]
	}
	return "<end>"
}
