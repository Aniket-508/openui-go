package openuilang

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// fixtureLibrary loads the conformance fixtures' library.
func fixtureLibrary(t *testing.T) *Library {
	t.Helper()
	data, err := os.ReadFile("testdata/fixtures/1.0/library.json")
	if err != nil {
		t.Fatal(err)
	}
	lib, err := ParseLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

// jsonValue reads JSON test data.
func jsonValue(t *testing.T, text string) Value {
	t.Helper()
	v, err := ParseJSON([]byte(text))
	if err != nil {
		t.Fatalf("ParseJSON(%s): %v", text, err)
	}
	return v
}

func TestParseLibraryFixture(t *testing.T) {
	lib := fixtureLibrary(t)
	if lib.ID() != "fixtures" || lib.Version() != "1.0.0" || lib.Root() != "Stack" {
		t.Errorf("id, version, root = %q, %q, %q", lib.ID(), lib.Version(), lib.Root())
	}
	want := []string{"Stack", "Card", "Text", "Tag", "Metric", "Button", "Form", "Input", "Select", "SelectItem", "Table", "Col"}
	if got := lib.ComponentNames(); !slices.Equal(got, want) {
		t.Errorf("ComponentNames() = %v, want %v", got, want)
	}
	for _, name := range []string{"ActionExpression", "OpenUrl", "CopyToClipboard"} {
		if lib.component(name) != nil {
			t.Errorf("%s is data, not a component", name)
		}
	}

	bindable := map[string][]string{"Input": {"value"}, "Select": {"value"}, "Button": nil, "Form": nil}
	for name, want := range bindable {
		var got []string
		for _, p := range lib.component(name).params {
			if p.bindable {
				got = append(got, p.name)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s bindable props = %v, want %v", name, got, want)
		}
	}

	metric := lib.component("Metric")
	if metric.description != "A labeled number" || metric.signature != "Metric(label: string, value: number)" {
		t.Errorf("Metric = %q, %q", metric.description, metric.signature)
	}
	if got := signature("Metric", metric.params); got != "Metric(label*: string, value*: number)" {
		t.Errorf("Metric signature = %q", got)
	}

	upper := lib.function("Upper")
	if upper == nil || upper.kind != kindFunction || upper.builtin || len(upper.params) != 1 ||
		upper.params[0].name != "text" || !upper.params[0].required || !Equal(upper.returns, jsonValue(t, `{"type":"string"}`)) {
		t.Fatalf("Upper = %+v", upper)
	}
	copyAction := lib.action("CopyToClipboard")
	if copyAction == nil || copyAction.kind != kindAction || copyAction.returns != nil {
		t.Fatalf("CopyToClipboard = %+v", copyAction)
	}
	if lib.action("Upper") != nil || lib.function("CopyToClipboard") != nil {
		t.Error("function and action lookups cross kinds")
	}

	count := lib.call("Count")
	if count == nil || !count.builtin || count.kind != kindFunction || count.lazy || lib.function("Count") != nil {
		t.Errorf("Count = %+v", count)
	}
	if each := lib.call("Each"); each == nil || !each.lazy {
		t.Errorf("Each = %+v", each)
	}
	if action := lib.call("Action"); action == nil || action.kind != kindAction || !action.params[0].required {
		t.Errorf("Action = %+v", action)
	}
}

func TestLibraryInlinesDataRefs(t *testing.T) {
	button := fixtureLibrary(t).component("Button")
	action := button.params[1]
	if action.name != "action" {
		t.Fatalf("param 1 = %q", action.name)
	}
	anyOf, ok := field(action.schema, "anyOf")
	if !ok || len(anyOf.(List)) != 3 {
		t.Errorf("action schema = %s, want ActionExpression's body", MarshalJSON(action.schema))
	}
	// A restricted action slot's options are action shapes, not refs.
	share, _ := field(button.params[3].schema, "anyOf")
	for _, option := range share.(List) {
		if _, ok := field(option, "$ref"); ok {
			t.Errorf("share option %s kept its $ref", MarshalJSON(option))
		}
	}
	// A component slot keeps its refs.
	items, _ := field(fixtureLibrary(t).component("Table").params[0].schema, "items")
	if !Equal(items, jsonValue(t, `{"$ref":"#/$defs/Col"}`)) {
		t.Errorf("Table columns items = %s", MarshalJSON(items))
	}
}

func TestNewLibraryNamedTypes(t *testing.T) {
	lib, err := ParseLibrary([]byte(`{
		"schema": {
			"properties": {"Chart": {"$ref": "#/$defs/Chart"}, "Tree": {"$ref": "#/$defs/Tree"}},
			"$defs": {
				"Chart": {"type": "object", "properties": {
					"format": {"$ref": "#/$defs/Format", "default": "pct"},
					"note": {"type": "string", "default": null}
				}},
				"Tree": {"type": "object", "properties": {"node": {"$ref": "#/$defs/Node"}}},
				"Format": {"type": "string", "enum": ["pct", "abs"], "description": "how"},
				"Node": {"type": "object", "properties": {"kids": {"type": "array", "items": {"$ref": "#/$defs/Node"}}}},
				"__schema0": {"type": "object"}
			}
		}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := lib.ComponentNames(); !slices.Equal(got, []string{"Chart", "Tree"}) {
		t.Errorf("ComponentNames() = %v", got)
	}
	format := lib.component("Chart").params[0]
	want := jsonValue(t, `{"type":"string","enum":["pct","abs"],"description":"how","default":"pct"}`)
	if !Equal(format.schema, want) || !format.hasDefault || format.def != String("pct") {
		t.Errorf("format = %s (default %v)", MarshalJSON(format.schema), format.def)
	}
	if got := typeName(format.schema); got != `"pct"|"abs"` {
		t.Errorf("typeName(format) = %q", got)
	}
	note := lib.component("Chart").params[1]
	if !note.hasDefault || note.def != nil {
		t.Errorf("a null default must count: %+v", note)
	}
	// A self-referring shape is inlined once and stays a $ref inside itself.
	node := lib.component("Tree").params[0].schema
	kids, _ := field(mapValue(mapField(asMap(node), "properties"), "kids"), "items")
	if !Equal(kids, jsonValue(t, `{"$ref":"#/$defs/Node"}`)) {
		t.Errorf("Node kids items = %s", MarshalJSON(kids))
	}
}

// A named params object and refs inside individual params must enforce the
// same constraints on literals and on values that arrive at runtime.
func TestLibraryCallDataRefs(t *testing.T) {
	lib, err := ParseLibrary([]byte(`{
		"properties": {"View": {}},
		"$defs": {
			"View": {"type": "object", "properties": {"label": {}, "action": {}}},
			"Label": {"type": "string"},
			"Args": {"type": "object", "properties": {"text": {"$ref": "#/$defs/Label"}}, "required": ["text"]}
		},
		"functions": {"Echo": {"params": {"$ref": "#/$defs/Args"}, "returns": {"$ref": "#/$defs/Label"}}},
		"actions": {"Send": {"params": {
			"type": "object", "properties": {"text": {"$ref": "#/$defs/Label"}}, "required": ["text"]
		}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	literal := Parse(`root = View(@Echo(42), @Send(42))`, lib)
	if len(literal.Errors) != 2 {
		t.Fatalf("literal problems = %+v", literal.Errors)
	}
	for _, pr := range literal.Errors {
		if pr.Code != "type-mismatch" || pr.Path != "/text" {
			t.Errorf("literal problem = %+v", pr)
		}
	}

	p := Parse("$input = 42\nroot = View(@Echo($input), @Send($input))", lib)
	if len(p.Errors) != 0 {
		t.Fatal(p.Errors)
	}
	rt := NewRuntime(lib)
	rt.Functions = map[string]Function{
		"Echo": func(args *Map) (Value, error) {
			if got := mapValue(args, "text"); got != String("ok") {
				t.Errorf("host received %v, want only the valid text", got)
			}
			return Number(42), nil
		},
	}
	rt.SetProgram(p, false)
	tree, problems := rt.Tree()
	if len(problems) != 2 || tree == nil || tree.Prop("label") != nil || tree.Prop("action").(*Plan).Len() != 0 {
		t.Fatalf("invalid input: tree = %+v, problems = %+v", tree, problems)
	}
	for _, pr := range problems {
		if pr.Code != "runtime-error" || !strings.Contains(pr.Message, `"/text"`) {
			t.Errorf("runtime problem = %+v", pr)
		}
	}

	rt.SetState("$input", String("ok"))
	tree, problems = rt.Tree()
	if len(problems) != 1 || !strings.Contains(problems[0].Message, `"/returns"`) ||
		tree == nil || tree.Prop("label") != nil || tree.Prop("action").(*Plan).Len() != 1 {
		t.Errorf("invalid return: tree = %+v, problems = %+v", tree, problems)
	}
}

func TestNewLibraryWithoutProperties(t *testing.T) {
	lib, err := NewLibrary(jsonValue(t, `{
		"$defs": {
			"Card": {"type": "object", "properties": {"go": {"$ref": "#/$defs/ActionExpression"}, "c": {"$ref": "#/$defs/Card"}}},
			"ActionExpression": {"anyOf": []},
			"Ping": {"type": "object", "properties": {"n": {"type": "number"}}}
		},
		"actions": {"Ping": {"params": {"type": "object", "properties": {"n": {"type": "number"}}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := lib.ComponentNames(); !slices.Equal(got, []string{"Card"}) {
		t.Errorf("ComponentNames() = %v: without properties only action names are data", got)
	}
	params := lib.component("Card").params
	if !Equal(params[0].schema, jsonValue(t, `{"anyOf":[]}`)) || !Equal(params[1].schema, jsonValue(t, `{"$ref":"#/$defs/Card"}`)) {
		t.Errorf("Card params = %s, %s", MarshalJSON(params[0].schema), MarshalJSON(params[1].schema))
	}
}

func TestNewLibraryErrors(t *testing.T) {
	tests := []struct{ name, spec, want string }{
		{"not an object", `[]`, "not a JSON object"},
		{"schema not an object", `{"schema": 1}`, "schema is not a JSON object"},
		{
			"unknown root", `{"root": "Page", "schema": {"properties": {"Card": {}}, "$defs": {"Card": {}}}}`,
			`root component "Page" was not found in components. Available components: Card`,
		},
		{"function named like a built-in", `{"schema": {"functions": {"Count": {}}}}`, `function "Count" collides`},
		{
			"action named like a component", `{"schema": {"properties": {"Card": {}}, "$defs": {"Card": {}}, "actions": {"Card": {}}}}`,
			`action "Card" collides`,
		},
		{"action named like a function", `{"schema": {"functions": {"Go": {}}, "actions": {"Go": {}}}}`, `action "Go" collides`},
		{"reserved name", `{"schema": {"actions": {"Query": {}}}}`, `action "Query" collides`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseLibrary([]byte(tt.spec))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
	if _, err := ParseLibrary([]byte(`{`)); err == nil {
		t.Error("ParseLibrary accepted bad JSON")
	}
}

func TestBuiltinLibrary(t *testing.T) {
	lib := builtinLibrary()
	if len(lib.ComponentNames()) != 0 || lib.Root() != "" {
		t.Errorf("builtins have components %v, root %q", lib.ComponentNames(), lib.Root())
	}
	for _, name := range []string{"Count", "Each", "Run", "ToAssistant", "Reset", "Action"} {
		if c := lib.call(name); c == nil || !c.builtin {
			t.Errorf("call(%q) = %+v", name, c)
		}
	}
	if got := lib.call("Filter").params; len(got) != 4 || got[3].name != "value" || got[3].required {
		t.Errorf("Filter params = %+v", got)
	}
}

// Built-ins are case-sensitive: a lowercase name is free for a statement.
func TestIsReserved(t *testing.T) {
	for name, want := range map[string]bool{
		"Count": true, "Each": true, "ToAssistant": true, "Action": true, "Query": true, "Mutation": true,
		"Stack": false, "count": false, "ActionExpression": false,
	} {
		if got := IsReserved(name); got != want {
			t.Errorf("IsReserved(%q) = %v, want %v", name, got, want)
		}
	}
}

// A Library keeps its own copy of the spec: neither the spec handed to
// NewLibrary nor the one Spec returns changes it.
func TestLibraryOwnsItsSpec(t *testing.T) {
	spec := jsonValue(t, `{
		"$defs": {"Text": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}},
		"functions": {"Up": {"params": {"type": "object", "properties": {"s": {"type": "string"}}}}}
	}`)
	lib, err := NewLibrary(spec)
	if err != nil {
		t.Fatal(err)
	}
	hint := lib.signatureHint("Text")
	mapField(mapField(spec.(*Map), "$defs"), "Text").Delete("properties")
	mapField(mapField(mapField(spec.(*Map), "functions"), "Up"), "params").Set("type", String("array"))
	mapField(lib.Spec().(*Map), "$defs").Delete("Text")
	if got := lib.signatureHint("Text"); got != hint || hint == "" {
		t.Errorf("hint = %q, want %q", got, hint)
	}
	if _, ok := mapField(lib.Spec().(*Map), "$defs").Get("Text"); !ok {
		t.Error("deleting from Spec() changed the library")
	}
	if got := stringField(asMap(lib.function("Up").paramsSchema), "type"); got != "object" {
		t.Errorf("Up params type = %q", got)
	}
}
