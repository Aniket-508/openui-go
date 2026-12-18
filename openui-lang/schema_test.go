package openuilang

import (
	"slices"
	"testing"
)

func TestCheckValue(t *testing.T) {
	lib := fixtureLibrary(t)
	text := &Element{Name: "Text", Props: NewMap(0)}
	children := `{"type":"array","items":{"anyOf":[{"$ref":"#/$defs/Text"},{"$ref":"#/$defs/Card"}]}}`
	tests := []struct {
		name    string
		schema  string
		value   Value
		partial bool
		result  checkResult
		want    string // JSON of the changed value
		errors  []string
	}{
		{name: "string passes", schema: `{"type":"string"}`, value: String("x"), result: checkSame},
		{name: "integer is number", schema: `{"type":"integer"}`, value: Number(1.5), result: checkSame},
		{
			name: "scalar mismatch", schema: `{"type":"string"}`, value: Number(5), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects string but got number`},
		},
		{
			name: "scalar mismatch while streaming", schema: `{"type":"boolean"}`, value: String("t"), partial: true,
			result: checkInvalid, errors: []string{`type-mismatch /p: field "/p" expects boolean but got string`},
		},
		{
			name: "list for a scalar", schema: `{"type":"number"}`, value: List{}, result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects number but got array`},
		},
		{
			name: "enum miss", schema: `{"type":"string","enum":["gray","green"]}`, value: String("purple"), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects one of ["gray", "green"] but got "purple"`},
		},
		{name: "enum waits while streaming", schema: `{"enum":["gray"]}`, value: String("gr"), partial: true, result: checkSame},
		{name: "enum skips objects", schema: `{"enum":["a"]}`, value: List{}, result: checkSame},
		{
			name: "const miss", schema: `{"const":1}`, value: Number(2), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects one of [1] but got 2`},
		},
		{name: "unconstrained", schema: `{"description":"x"}`, value: List{Number(1)}, result: checkSame},
		{name: "not a schema", schema: `true`, value: Number(1), result: checkSame},
		{name: "null", schema: `{"type":"string"}`, value: nil, result: checkSame},
		{name: "expression", schema: `{"type":"string"}`, value: exprValue{stateNode{"$x"}}, result: checkSame},
		{
			name: "binding for a string", schema: `{"type":"string"}`, value: Binding("$x"), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects string but got object`},
		},
		{
			name: "bare value for a list", schema: `{"type":"array"}`, value: String("x"), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects array but got string`},
		},
		{
			name: "component for a string", schema: `{"type":"string"}`, value: text, result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects string but got component "Text"`},
		},
		{
			name: "component for an enum", schema: `{"enum":["a"]}`, value: text, result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects a literal value but got component "Text"`},
		},
		{name: "component in a component slot", schema: `{"$ref":"#/$defs/Card"}`, value: text, result: checkSame},
		{name: "component unconstrained", schema: `{}`, value: text, result: checkSame},
		{
			name: "data in a component slot", schema: `{"anyOf":[{"$ref":"#/$defs/Text"},{"$ref":"#/$defs/Card"}]}`,
			value: NewMap(0), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects Text | Card but got plain object`},
		},
		{name: "data in a mixed slot", schema: `{"anyOf":[{"$ref":"#/$defs/Text"},{"type":"string"}]}`, value: String("x"), result: checkSame},
		{name: "data in a data ref slot", schema: `{"$ref":"#/$defs/Format"}`, value: String("x"), result: checkSame},
		{
			name: "list items pruned", schema: children,
			value: List{text, String("x"), nil, jsonValue(t, `{"a":1}`), Number(3)}, result: checkChanged,
			want: `[{"type":"Text","props":{}},null]`,
			errors: []string{
				`type-mismatch /p/1: field "/p/1" expects Text | Card but got string`,
				`type-mismatch /p/3: field "/p/3" expects Text | Card but got plain object`,
				`type-mismatch /p/4: field "/p/4" expects Text | Card but got number`,
			},
		},
		{name: "list without item schema", schema: `{"type":"array","items":[]}`, value: List{Number(1)}, result: checkSame},
		{
			name: "object for a string", schema: `{"type":"object"}`, value: String("x"), result: checkInvalid,
			errors: []string{`type-mismatch /p: field "/p" expects object but got string`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{lib: lib, partial: tt.partial}
			got, result := r.checkValue(tt.value, jsonValue(t, tt.schema), "C", "/p")
			if result != tt.result {
				t.Errorf("result = %v, want %v", result, tt.result)
			}
			if tt.result == checkChanged && string(MarshalJSON(got)) != tt.want {
				t.Errorf("value = %s, want %s", MarshalJSON(got), tt.want)
			}
			if tt.result == checkSame && !Equal(got, tt.value) {
				t.Errorf("value = %s, want it unchanged", MarshalJSON(got))
			}
			if errs := problemLines(r.errors); !slices.Equal(errs, tt.errors) {
				t.Errorf("errors = %q, want %q", errs, tt.errors)
			}
		})
	}
}

// TestCheckObjectEdgeRule covers spec §8.2's recovery: a default steps in, an
// invalid optional prop is left out, and an invalid required one makes the
// parent invalid.
func TestCheckObjectEdgeRule(t *testing.T) {
	schema := `{"type":"object","properties":{
		"name":{"type":"string"},
		"size":{"type":"number","default":1},
		"tone":{"enum":["a","b"]},
		"kind":{"type":"string","default":null}
	},"required":["name","size"]}`
	tests := []struct {
		name    string
		value   string
		partial bool
		result  checkResult
		want    string
		errors  []string
	}{
		{name: "valid", value: `{"name":"x","size":2}`, result: checkSame},
		{name: "missing required with default", value: `{"name":"x"}`, result: checkChanged, want: `{"name":"x","size":1}`},
		{name: "null required with default keeps its place", value: `{"size":null,"name":"x"}`, result: checkChanged, want: `{"size":1,"name":"x"}`},
		{
			name: "missing required", value: `{"size":2}`, result: checkInvalid,
			errors: []string{`missing-required /p/name: missing required field "/p/name"`},
		},
		{
			name: "null required", value: `{"name":null}`, result: checkInvalid,
			errors: []string{`null-required /p/name: required field "/p/name" cannot be null`},
		},
		{name: "required waits while streaming", value: `{}`, partial: true, result: checkSame},
		{
			name: "invalid required uses its default", value: `{"name":"x","size":"big"}`, result: checkChanged,
			want: `{"name":"x","size":1}`, errors: []string{`type-mismatch /p/size: field "/p/size" expects number but got string`},
		},
		{
			name: "invalid optional is left out", value: `{"name":"x","size":2,"tone":"c","extra":true}`, result: checkChanged,
			want:   `{"name":"x","size":2,"extra":true}`,
			errors: []string{`type-mismatch /p/tone: field "/p/tone" expects one of ["a", "b"] but got "c"`},
		},
		{
			name: "invalid optional with a null default", value: `{"name":"x","size":2,"kind":5}`, result: checkChanged,
			want:   `{"name":"x","size":2,"kind":null}`,
			errors: []string{`type-mismatch /p/kind: field "/p/kind" expects string but got number`},
		},
		{
			name: "invalid required makes the parent invalid", value: `{"name":5,"size":2}`, result: checkInvalid,
			errors: []string{`type-mismatch /p/name: field "/p/name" expects string but got number`},
		},
		{
			name: "every problem is reported", value: `{"tone":"z"}`, result: checkInvalid,
			errors: []string{
				`missing-required /p/name: missing required field "/p/name"`,
				`type-mismatch /p/tone: field "/p/tone" expects one of ["a", "b"] but got "z"`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value := jsonValue(t, tt.value)
			before := string(MarshalJSON(value))
			r := &report{lib: builtinLibrary(), partial: tt.partial}
			got, result := r.checkValue(value, jsonValue(t, schema), "C", "/p")
			if result != tt.result {
				t.Errorf("result = %v, want %v", result, tt.result)
			}
			if tt.result == checkChanged && string(MarshalJSON(got)) != tt.want {
				t.Errorf("value = %s, want %s", MarshalJSON(got), tt.want)
			}
			if after := string(MarshalJSON(value)); after != before {
				t.Errorf("input changed to %s", after)
			}
			if errs := problemLines(r.errors); !slices.Equal(errs, tt.errors) {
				t.Errorf("errors = %q, want %q", errs, tt.errors)
			}
		})
	}
}

// TestCheckNested checks that a nested invalid value travels up one edge at
// a time: a list item is always pruned, never its parent.
func TestCheckNested(t *testing.T) {
	schema := jsonValue(t, `{"type":"array","items":{"type":"object","properties":{"v":{"type":"number"}},"required":["v"]}}`)
	r := &report{lib: builtinLibrary()}
	got, result := r.checkValue(jsonValue(t, `[{"v":1},{"v":"x"},{"w":2}]`), schema, "Chart", "/rows")
	if result != checkChanged || string(MarshalJSON(got)) != `[{"v":1}]` {
		t.Errorf("got %s, %v", MarshalJSON(got), result)
	}
	want := []string{
		`type-mismatch /rows/1/v: field "/rows/1/v" expects number but got string`,
		`missing-required /rows/2/v: missing required field "/rows/2/v"`,
	}
	if errs := problemLines(r.errors); !slices.Equal(errs, want) {
		t.Errorf("errors = %q, want %q", errs, want)
	}
}

func problemLines(ps []Problem) []string {
	var out []string
	for i := range ps {
		out = append(out, ps[i].Code+" "+ps[i].Path+": "+ps[i].Message)
	}
	return out
}

// TestReportText pins the messages and hints of lang-core 1.3.1, which hosts
// paste back to the model (spec §8.3).
func TestReportText(t *testing.T) {
	lib := fixtureLibrary(t)
	components := "Stack, Card, Text, Tag, Metric, Button, Form, Input, Select, SelectItem, Table, Col"
	tests := []struct {
		name      string
		lib       *Library
		component string
		path      string
		issue     issue
		want      Problem
	}{
		{
			name: "unknown component", lib: lib, component: "Chart", issue: unknownComponent{},
			want: Problem{
				Code:    "unknown-component",
				Message: `Unknown component "Chart" — not found in catalog or builtins. Available components: ` + components,
				Hint:    "Available components: " + components,
			},
		},
		{
			name: "unknown component without a library", lib: builtinLibrary(), component: "Chart", issue: unknownComponent{},
			want: Problem{Code: "unknown-component", Message: `Unknown component "Chart" — not found in catalog or builtins`},
		},
		{
			name: "missing required", lib: lib, component: "Metric", path: "/value",
			issue: missingRequired{signature: "Metric(label*: string, value*: number)"},
			want: Problem{
				Code:    "missing-required",
				Message: `missing required field "/value" — signature: Metric(label*: string, value*: number)`,
				Hint:    "Signature: Metric(label*, value*) — * marks required",
			},
		},
		{
			name: "null required in a function", lib: lib, component: "Upper", path: "/text",
			issue: nullRequired{signature: "Upper(text*: string)"},
			want: Problem{
				Code:    "null-required",
				Message: `required field "/text" cannot be null — signature: Upper(text*: string)`,
			},
		},
		{
			name: "missing required in an action", lib: lib, component: "CopyToClipboard", path: "/text", issue: missingRequired{},
			want: Problem{
				Code:    "missing-required",
				Message: `missing required field "/text"`,
				Hint:    "Signature: CopyToClipboard(type*, params*) — * marks required",
			},
		},
		{
			name: "inline reserved", lib: lib, component: "Query", issue: inlineReserved{},
			want: Problem{
				Code:    "inline-reserved",
				Message: "Query() must be declared as a top-level statement, not used inline as a value",
				Hint:    "Declare as a top-level statement: myVar = Query(...)",
			},
		},
		{
			name: "excess args", lib: lib, component: "Text", issue: excessArgs{declared: 2, got: 3},
			want: Problem{Code: "excess-args", Message: "Text takes 2 arg(s), got 3 (1 excess dropped)"},
		},
		{
			name: "unknown function", lib: lib, component: "Nope", issue: unknownFunction{},
			want: Problem{
				Code:    "unknown-function",
				Message: `Unknown function "@Nope": not a built-in or action step. The call evaluates to null`,
			},
		},
		{
			name: "query cycle", lib: lib, component: "Query", issue: queryCycle{[]string{"a", "b"}},
			want: Problem{
				Code:    "query-cycle",
				Message: "Queries a, b read each other's results, so none of them can run first. They do not run",
			},
		},
		{
			name: "no root, no library root", lib: lib, issue: noRoot{noRootMissing},
			want: Problem{Code: "no-root", Message: "No root statement"},
		},
		{
			name: "no root", lib: lib, component: "Stack", issue: noRoot{noRootMissing},
			want: Problem{Code: "no-root", Message: "No root statement, and no statement calls the root component Stack"},
		},
		{
			name: "no root, fallback", lib: lib, component: "Stack", issue: noRoot{noRootFallback},
			want: Problem{
				Code:     "no-root",
				Message:  "No root statement. Rendering the first statement that calls the root component Stack",
				Severity: "warning",
			},
		},
		{
			name: "root not a component", lib: lib, component: "Stack", issue: noRoot{noRootNotComponent},
			want: Problem{Code: "no-root", Message: "root does not evaluate to a component"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{lib: tt.lib, current: "stmt"}
			r.push(tt.component, tt.path, tt.issue)
			want := tt.want
			want.Source, want.StatementID, want.Component, want.Path = SourceParser, "stmt", tt.component, tt.path
			if len(r.errors) != 1 || r.errors[0] != want {
				t.Errorf("got %+v\nwant %+v", r.errors, want)
			}
		})
	}
}

func TestResolveInvalid(t *testing.T) {
	tests := []struct {
		required, hasDefault bool
		def                  Value
		want                 resolution
	}{
		{required: true, hasDefault: true, def: Number(5), want: resolveDefault},
		{required: false, hasDefault: true, def: nil, want: resolveDefault},
		{required: true, want: resolveParent},
		{required: false, want: resolveOmit},
	}
	for _, tt := range tests {
		v, got := resolveInvalid(tt.required, tt.def, tt.hasDefault)
		if got != tt.want || !Equal(v, tt.def) {
			t.Errorf("resolveInvalid(%v, %v, %v) = %v, %v", tt.required, tt.def, tt.hasDefault, v, got)
		}
	}
}

func TestTypeName(t *testing.T) {
	tests := []struct{ schema, want string }{
		{`{"$ref":"#/$defs/Card"}`, "Card"},
		{`{"$ref":"#/$defs/"}`, ""},
		{`{"type":"string","enum":["a",1,true,null]}`, `"a"|1|true|null`},
		{`{"const":"x"}`, `"x"`},
		{`{"type":"integer"}`, "number"},
		{`{"type":"array"}`, "array"},
		{`{"type":["string","null"]}`, ""},
		{`{"anyOf":[]}`, ""},
		{`[]`, ""},
	}
	for _, tt := range tests {
		if got := typeName(jsonValue(t, tt.schema)); got != tt.want {
			t.Errorf("typeName(%s) = %q, want %q", tt.schema, got, tt.want)
		}
	}
	params := []param{
		{name: "a", required: true, schema: jsonValue(t, `{"type":"string"}`)},
		{name: "b", schema: jsonValue(t, `{"enum":["x","y"]}`)},
		{name: "c"},
	}
	if got := signature("F", params); got != `F(a*: string, b: "x"|"y", c)` {
		t.Errorf("signature = %q", got)
	}
}
