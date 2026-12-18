package openuilang

// System prompt generation (prompt spec §4): a port of lang-core's
// generateSystemPrompt (parser/prompt.ts). The prompt is a function of the
// LibrarySpec and the options, and every platform must produce it byte for
// byte (prompt spec §4.1), so the text, its order and its JavaScript string
// conversions follow lang-core exactly.

import (
	"iter"
	"strconv"
	"strings"
)

// PromptOptions selects what the system prompt teaches (prompt spec §4.2).
// It mirrors lang-core's SystemPromptOptions.
type PromptOptions struct {
	// ToolNames are tools known by name only. The tool list shows them
	// first, before Tools.
	ToolNames []string
	// Tools are the tools a program may call with Query and Mutation.
	Tools []Tool
	// ToolCalls teaches Query, Mutation and @Run. Nil means on when there are
	// tools.
	ToolCalls *bool
	// Bindings teaches $variables, @Set, @Reset and interactive filters. Nil
	// means the same as ToolCalls.
	Bindings *bool
	// BuiltinFunctions lists the built-in functions (@Count, @Sum, ...). Nil
	// means on when ToolCalls or Bindings is.
	BuiltinFunctions *bool
	// EditMode teaches answering with changed statements only (prompt spec
	// §6.4).
	EditMode bool
	// InlineMode teaches prose with fenced programs.
	InlineMode bool
	// Preamble replaces the opening paragraph. Empty means the default one.
	Preamble string
	// Examples are general examples; ToolExamples show Query and Mutation.
	// Both are listed, Examples first.
	Examples     []string
	ToolExamples []string
	// AdditionalRules are appended as "- rule" lines.
	AdditionalRules []string
}

// Tool describes a tool for the prompt, in the shape of an MCP tool.
type Tool struct {
	Name        string
	Description string
	// InputSchema and OutputSchema are JSON Schemas, as read by [ParseJSON]
	// so that property order is kept.
	InputSchema  Value
	OutputSchema Value
}

// SystemPrompt returns the system prompt that teaches a model to write
// OpenUI Lang for l (prompt spec §4): the Go equivalent of lang-core's
// generateSystemPrompt, byte for byte the same text for the same
// LibrarySpec and options. It lists the components by the signatures in the
// LibrarySpec's components, so a Library read from a bare JSON Schema gets
// a prompt without them.
func (l *Library) SystemPrompt(opts PromptOptions) string {
	return buildPrompt(l.spec, opts)
}

// buildPrompt renders the system prompt for LibrarySpec spec: lang-core's
// generateSystemPrompt({ library: spec, promptOptions: opts }). Only the
// LibrarySpec fields root, components, componentGroups, functions and actions
// are read; the options come from opts alone.
func buildPrompt(spec Value, opts PromptOptions) string {
	lib, _ := spec.(*Map)
	rootName := "Root"
	if v, _ := lib.Get("root"); v != nil {
		rootName = toString(v)
	}
	hasTools := len(opts.ToolNames)+len(opts.Tools) > 0
	toolCalls := flagOr(opts.ToolCalls, hasTools)
	bindings := flagOr(opts.Bindings, toolCalls)
	expressions := toolCalls || bindings

	components, _ := lib.Get("components")
	usesActionExpression := false
	for _, c := range jsEntries(components) {
		if sig, ok := specField(c, "signature"); ok {
			s, isString := sig.(String)
			if isString && strings.Contains(string(s), "ActionExpression") || restrictedSlot(sig) {
				usesActionExpression = true
				break
			}
		}
	}
	functions, _ := lib.Get("functions")
	actions, _ := lib.Get("actions")

	preamble := opts.Preamble
	if preamble == "" {
		preamble = defaultPreamble
	}
	parts := []string{
		preamble, "",
		syntaxRules(rootName, expressions, bindings), "",
		componentSignatures(lib, toolCalls, bindings, usesActionExpression),
	}

	// Library functions get the section alone when built-ins are not listed.
	var customFunctions []string
	for _, f := range jsEntries(functions) {
		customFunctions = append(customFunctions, functionLine(f))
	}
	if flagOr(opts.BuiltinFunctions, expressions) {
		parts = append(parts, "", builtinFunctionsSection(customFunctions, toolCalls))
	} else if len(customFunctions) > 0 {
		parts = append(parts, "", "## Built-in Functions\n\n"+strings.Join(customFunctions, "\n"))
	}

	if toolCalls {
		parts = append(parts, "", querySection, "", mutationSection)
	}

	// Library actions get the Action section alone when no component takes
	// an ActionExpression.
	var customActions []string
	for _, a := range jsEntries(actions) {
		customActions = append(customActions, "- "+functionLine(a))
	}
	if usesActionExpression {
		parts = append(parts, "", actionSection(toolCalls, bindings, customActions))
	} else if len(customActions) > 0 {
		parts = append(parts, "", actionHeader+"\n\nPass one step, or Action([...]) with several steps, as a button's action.\n\nAvailable steps:\n"+
			strings.Join(customActions, "\n"))
	}

	if toolCalls && bindings {
		parts = append(parts, "", interactiveFiltersSection)
	}
	if toolCalls {
		parts = append(parts, "", toolWorkflowSection)
	}
	if hasTools {
		parts = append(parts, "", toolsSection(opts.ToolNames, opts.Tools))
	}
	parts = append(parts, "", streamingRules(rootName, expressions, toolCalls))

	if len(opts.Examples)+len(opts.ToolExamples) > 0 {
		parts = append(parts, "", "## Examples", "")
		for _, ex := range [...][]string{opts.Examples, opts.ToolExamples} {
			for _, e := range ex {
				parts = append(parts, e, "")
			}
		}
	}
	if opts.EditMode {
		parts = append(parts, "", editModeSection)
	}
	if opts.InlineMode {
		parts = append(parts, "", inlineModeSection)
	}
	parts = append(parts, importantRules(rootName, toolCalls, bindings))
	if len(opts.AdditionalRules) > 0 {
		parts = append(parts, "")
		for _, rule := range opts.AdditionalRules {
			parts = append(parts, "- "+rule)
		}
	}
	return strings.Join(parts, "\n")
}

func flagOr(flag *bool, def bool) bool {
	if flag == nil {
		return def
	}
	return *flag
}

// specField reads entry.key as JavaScript does: a missing key, or any key of
// a value that is not an object, reads undefined (ok false).
func specField(entry Value, key string) (Value, bool) {
	m, ok := entry.(*Map)
	if !ok {
		return nil, false
	}
	return m.Get(key)
}

// templateString is `${v}` for a value read with specField.
func templateString(v Value, ok bool) string {
	if !ok {
		return "undefined"
	}
	return toString(v)
}

// joinString is how Array.prototype.join writes an element: null and
// undefined become "".
func joinString(v Value) string {
	if v == nil {
		return ""
	}
	return toString(v)
}

// restrictedSlot is lang-core's RESTRICTED_SLOT test, /[:|] @[A-Z]/, on a
// signature: a prop that takes only some actions, such as
// `share?: @CopyToClipboard | @OpenUrl`.
func restrictedSlot(signature Value) bool {
	s := joinString(signature)
	for i := 0; i+3 < len(s); i++ {
		if (s[i] == ':' || s[i] == '|') && s[i+1] == ' ' && s[i+2] == '@' && s[i+3] >= 'A' && s[i+3] <= 'Z' {
			return true
		}
	}
	return false
}

// jsEntries iterates over Object.entries(v): an object's entries in
// JavaScript property order (see Map), or a list's elements keyed by
// index. Anything else has none.
func jsEntries(v Value) iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		switch v := v.(type) {
		case *Map:
			for k, val := range v.All() {
				if !yield(k, val) {
					return
				}
			}
		case List:
			for i, val := range v {
				if !yield(strconv.Itoa(i), val) {
					return
				}
			}
		}
	}
}

// includesKey is required.includes(k) on a schema's `required`: list
// membership, or a substring test when it is a string.
func includesKey(required Value, k string) bool {
	switch r := required.(type) {
	case List:
		for _, v := range r {
			if s, ok := v.(String); ok && string(s) == k {
				return true
			}
		}
	case String:
		return strings.Contains(string(r), k)
	}
	return false
}

const defaultPreamble = "You are an AI assistant that responds using openui-lang, a declarative UI language. Your ENTIRE response must be valid openui-lang code — no markdown, no explanations, just openui-lang."

func syntaxRules(rootName string, expressions, bindings bool) string {
	lines := []string{
		"## Syntax Rules",
		"",
		"1. Each statement is on its own line: `identifier = Expression`",
		"2. `root` is the entry point — every program must define `root = " + rootName + "(...)`",
		`3. Expressions are: strings ("..."), numbers, booleans (true/false), null, arrays ([...]), objects ({...}), or component calls TypeName(arg1, arg2, ...)`,
		"4. Use references for readability: define `name = ...` on one line, then use `name` later",
		"5. EVERY variable (except root) MUST be referenced by at least one other variable. Unreferenced variables are silently dropped and will NOT render. Always include defined variables in their parent's children/items array.",
		"6. Arguments are POSITIONAL (order matters, not names). Write `SomeComp([children], \"row\", \"l\")` NOT `SomeComp([children], direction: \"row\", gap: \"l\")` — colon syntax is NOT supported and silently breaks",
		"7. Optional arguments can be omitted from the end",
	}
	rule := 8
	numbered := func(text string) {
		lines = append(lines, strconv.Itoa(rule)+". "+text)
		rule++
	}
	if bindings {
		numbered("Declare mutable state with `$varName = defaultValue`. Components marked with `$binding` can read/write these. Undeclared $variables are auto-created with null default.")
	}
	if expressions {
		numbered("String concatenation: `\"text\" + $var + \"more\"`")
		numbered("Dot member access: `query.field` reads a field; on arrays it extracts that field from every element")
		numbered("Index access: `arr[0]`, `data[index]`")
		numbered("Arithmetic operators: +, -, *, /, % (work on numbers; + is string concat when either side is a string)")
		numbered("Comparison: ==, !=, >, <, >=, <=")
		numbered("Logical: &&, ||, ! (prefix)")
		numbered("Ternary: `condition ? valueIfTrue : valueIfFalse`")
		numbered("Parentheses for grouping: `(a + b) * c`")
	}
	lines = append(lines, "- Strings use double quotes with backslash escaping")
	return strings.Join(lines, "\n")
}

// functionLine is a function or action entry of the LibrarySpec as a prompt
// line: "@Signature — description".
func functionLine(f Value) string {
	sig, ok := specField(f, "signature")
	line := "@" + templateString(sig, ok)
	if desc, ok := specField(f, "description"); truthy(desc) {
		line += " — " + templateString(desc, ok)
	}
	return line
}

// builtinFunctionLines are the prompt lines of the built-in functions (spec
// §3.4), as lang-core renders them from their schemas.
const builtinFunctionLines = "@Count(array: any[]) → number — Returns array length\n" +
	"@First(array: any[]) → any — Returns first element of array\n" +
	"@Last(array: any[]) → any — Returns last element of array\n" +
	"@Sum(numbers: number[]) → number — Sum of numeric array\n" +
	"@Avg(numbers: number[]) → number — Average of numeric array\n" +
	"@Min(numbers: number[]) → number — Minimum value in array\n" +
	"@Max(numbers: number[]) → number — Maximum value in array\n" +
	"@Sort(array: any[], field: string, direction?: \"asc\" | \"desc\") → any[] — Sort array by field. Direction: \"asc\" (default) or \"desc\"\n" +
	"@Filter(array: any[], field: string, operator: \"==\" | \"!=\" | \">\" | \"<\" | \">=\" | \"<=\" | \"contains\", value: any) → any[] — Filter array by field value\n" +
	"@Round(number: number | number[], decimals?: number) → number | number[] — Round to N decimal places (default 0)\n" +
	"@Abs(number: number | number[]) → number | number[] — Absolute value\n" +
	"@Floor(number: number | number[]) → number | number[] — Round down to nearest integer\n" +
	"@Ceil(number: number | number[]) → number | number[] — Round up to nearest integer\n" +
	"@Each(array: any[], varName: string, template: any) — Evaluate template for each element. varName is the loop variable — use it ONLY inside the template expression (inline). Do NOT create a separate statement for the template."

// builtinStepLines are the prompt lines of the built-in actions (spec §6.3),
// as lang-core renders them from their schemas.
var builtinStepLines = []struct{ name, line string }{
	{"Run", "@Run(ref: Query | Mutation) — Execute a Mutation or re-fetch a Query (ref must be a declared Query/Mutation)"},
	{"ToAssistant", "@ToAssistant(message: string, context?: any) — Send a message to the assistant (for conversational buttons like \"Tell me more\", \"Explain this\"). The optional context is any value (object, array, string, number) passed to the assistant as hidden data, e.g. @ToAssistant(\"Show details\", {orderId: 42})"},
	{"OpenUrl", "@OpenUrl(url: string) — Navigate to a URL"},
	{"Set", "@Set(variable: $variable, value: any) — Set a $variable to a specific value"},
	{"Reset", "@Reset(variable: $variable) — Reset $variables to their declared defaults; pass several to reset each (e.g. @Reset($title, $priority) restores $title=\"\" and $priority=\"medium\")"},
}

// promptSteps iterates over the built-in actions the prompt teaches: @Run
// needs tool calls, @Set and @Reset need bindings.
func promptSteps(toolCalls, bindings bool) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for _, s := range builtinStepLines {
			switch s.name {
			case "Run":
				if !toolCalls {
					continue
				}
			case "Set", "Reset":
				if !bindings {
					continue
				}
			}
			if !yield(s.name, s.line) {
				return
			}
		}
	}
}

func builtinFunctionsSection(custom []string, toolCalls bool) string {
	on := "data"
	if toolCalls {
		on = "Query results"
	}
	lines := builtinFunctionLines
	if len(custom) > 0 {
		lines += "\n" + strings.Join(custom, "\n")
	}
	return "## Built-in Functions\n" +
		"\n" +
		"Data functions prefixed with `@` to distinguish from components. These are the ONLY functions available — do NOT invent new ones.\n" +
		"Use @-prefixed built-in functions (@Count, @Sum, @Avg, @Min, @Max, @Round) on " + on + ". Do NOT hardcode computed values.\n" +
		"\n" +
		lines + "\n" +
		"\n" +
		builtinFunctionsTail
}

const actionHeader = "## Action — Button Behavior"

func actionSection(toolCalls, bindings bool, custom []string) string {
	var steps []string
	for _, line := range promptSteps(toolCalls, bindings) {
		steps = append(steps, "- "+line)
	}
	steps = append(steps, custom...)

	examples := navExample
	rules := "- An action can be assigned to a variable or inlined: Button(\"Go\", onSubmit) and Button(\"Go\", Action([...])) both work"
	if toolCalls {
		examples = mutationExample + "\n\n" + navExample
		rules += "\n- If a @Run(mutation) step fails, remaining steps are skipped (halt on failure)" +
			"\n- @Run(queryRef) re-fetches the query (fire-and-forget, cannot fail)"
	}
	return actionHeader + "\n\n" + actionIntro + "\n\nAvailable steps:\n" + strings.Join(steps, "\n") +
		"\n\n" + examples + "\n\n" + rules
}

func streamingRules(rootName string, expressions, toolCalls bool) string {
	steps := []string{"1. `root = " + rootName + "(...)` — UI shell appears immediately"}
	if expressions {
		steps = append(steps, "2. $variable declarations — state ready for bindings")
		if toolCalls {
			steps = append(steps, "3. Query statements — defaults resolve immediately so components render with data")
		}
		n := len(steps)
		steps = append(steps,
			strconv.Itoa(n+1)+". Component definitions — fill in with data already available",
			strconv.Itoa(n+2)+". Data values — leaf content last")
	} else {
		steps = append(steps,
			"2. Component definitions — fill in as they stream",
			"3. Data values — leaf content last")
	}
	return streamingIntro + "\n" + strings.Join(steps, "\n") + "\n\n" +
		"Always write the root = " + rootName + "(...) statement first so the UI shell appears immediately, even before child data has streamed in."
}

func importantRules(rootName string, toolCalls, bindings bool) string {
	verify := []string{
		"1. root = " + rootName + "(...) is the FIRST line (for optimal streaming).",
		"2. Every referenced name is defined. Every defined name (other than root) is reachable from root.",
	}
	if toolCalls {
		verify = append(verify, "3. Every Query result is referenced by at least one component.")
	}
	if bindings {
		n := "3"
		if toolCalls {
			n = "4"
		}
		verify = append(verify, n+". Every $binding appears in at least one component or expression.")
	}
	if toolCalls && bindings {
		verify = append(verify, "5. Every visible filter $binding appears in at least one Query args object.")
	}
	return "## Important Rules\n" +
		"- Choose components that best represent the content (tables for comparisons, charts for trends, forms for input, etc.)\n" +
		"\n" +
		"## Final Verification\n" +
		"Before finishing, walk your output and verify:\n" +
		strings.Join(verify, "\n")
}

// jsonSchemaTypeStr writes a tool's JSON Schema as a TypeScript-like type:
// `{days: number, region?: "eu" | "us"}`.
func jsonSchemaTypeStr(schema Value) string {
	typ, _ := specField(schema, "type")
	switch typ {
	case String("string"):
		if values, ok := specField(schema, "enum"); ok {
			if values, ok := values.(List); ok {
				alts := make([]string, len(values))
				for i, v := range values {
					alts[i] = `"` + toString(v) + `"`
				}
				return strings.Join(alts, " | ")
			}
		}
		return "string"
	case String("number"), String("integer"):
		return "number"
	case String("boolean"):
		return "boolean"
	case String("array"):
		if items, _ := specField(schema, "items"); truthy(items) {
			return jsonSchemaTypeStr(items) + "[]"
		}
		return "any[]"
	case String("object"):
		props, _ := specField(schema, "properties")
		fields := objectFields(props, schema)
		if fields == nil {
			return "object"
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	return "any"
}

// objectFields writes the properties of an object schema as `name?: type`
// fields, or returns nil when there are none.
func objectFields(props, schema Value) []string {
	required, _ := specField(schema, "required")
	var fields []string
	for k, v := range jsEntries(props) {
		opt := "?"
		if includesKey(required, k) {
			opt = ""
		}
		fields = append(fields, k+opt+": "+jsonSchemaTypeStr(v))
	}
	return fields
}

// defaultForSchema is the Query default a tool's output schema suggests:
// empty strings, zeros, false, empty lists and objects of those.
func defaultForSchema(schema Value) Value {
	typ, _ := specField(schema, "type")
	switch typ {
	case String("string"):
		return String("")
	case String("number"), String("integer"):
		return Number(0)
	case String("boolean"):
		return Bool(false)
	case String("array"):
		return List{}
	case String("object"):
		props, _ := specField(schema, "properties")
		out := NewMap(0)
		for k, v := range jsEntries(props) {
			out.Set(k, defaultForSchema(v))
		}
		return out
	}
	return nil
}

func toolSignature(t Tool) string {
	var args string
	if truthy(t.InputSchema) {
		props, _ := specField(t.InputSchema, "properties")
		args = strings.Join(objectFields(props, t.InputSchema), ", ")
	}
	line := "- " + t.Name + "(" + args + ")"
	if truthy(t.OutputSchema) {
		line += " → " + jsonSchemaTypeStr(t.OutputSchema)
	}
	if t.Description != "" {
		line += "\n  " + t.Description
	}
	return line
}

func toolsSection(names []string, tools []Tool) string {
	lines := []string{
		"## Available Tools",
		"",
		"Use these with Query() for read operations or Mutation() for write operations. The LLM decides which is appropriate based on the tool's purpose.",
		"",
	}
	for _, name := range names {
		lines = append(lines, "- "+name)
	}
	withOutput := false
	for _, t := range tools {
		lines = append(lines, toolSignature(t))
		withOutput = withOutput || truthy(t.OutputSchema)
	}
	if withOutput {
		lines = append(lines, "", "### Default values for Query results", "", "Use these shapes as minimal Query defaults:")
		for _, t := range tools {
			if truthy(t.OutputSchema) {
				lines = append(lines, "- "+t.Name+": `"+string(MarshalJSON(defaultForSchema(t.OutputSchema)))+"`")
			}
		}
	}
	lines = append(lines, "",
		"CRITICAL: Use ONLY the tools listed above in Query() and Mutation() calls. Do NOT invent or guess tool names. If the user asks for functionality that doesn't match any available tool, use realistic mock data instead of fabricating a tool call.")
	return strings.Join(lines, "\n")
}

// componentSignatures is the component list (prompt spec §5), split into
// componentGroups when the library has them, ungrouped ones under "Other".
func componentSignatures(lib *Map, toolCalls, bindings, usesActionExpression bool) string {
	components, _ := lib.Get("components")
	lines := []string{
		"## Component Signatures",
		"",
		"Arguments marked with ? are optional. Sub-components can be inline or referenced; prefer references for better streaming.",
	}
	if usesActionExpression {
		var steps []string
		for name := range promptSteps(toolCalls, bindings) {
			steps = append(steps, "@"+name)
		}
		actions, _ := lib.Get("actions")
		for name := range jsEntries(actions) {
			steps = append(steps, "@"+name)
		}
		lines = append(lines, "Props typed `ActionExpression` accept one @step, or Action([@steps...]) for several. See the Action section for available steps ("+
			strings.Join(steps, ", ")+").")
		for _, c := range jsEntries(components) {
			if sig, _ := specField(c, "signature"); restrictedSlot(sig) {
				lines = append(lines, "Props typed like `@OpenUrl | @ToAssistant` accept only the steps listed.")
				break
			}
		}
	}
	usesBindings := bindings
	for _, c := range jsEntries(components) {
		if usesBindings {
			break
		}
		sig, _ := specField(c, "signature")
		s, ok := sig.(String)
		usesBindings = ok && strings.Contains(string(s), "$binding")
	}
	if usesBindings {
		lines = append(lines, "Props marked `$binding<type>` accept a `$variable` reference for two-way binding.")
	}

	groups, _ := lib.Get("componentGroups")
	groupList, _ := groups.(List)
	if len(groupList) == 0 {
		lines = append(lines, "")
		for _, c := range jsEntries(components) {
			lines = append(lines, componentLine(c))
		}
		return strings.Join(lines, "\n")
	}
	grouped := make(map[string]bool)
	for _, group := range groupList {
		name, ok := specField(group, "name")
		lines = append(lines, "", "### "+templateString(name, ok))
		names, _ := specField(group, "components")
		nameList, _ := names.(List)
		for _, n := range nameList {
			key := toString(n)
			if grouped[key] {
				continue
			}
			comp, _ := specField(components, key)
			if !truthy(comp) {
				continue
			}
			grouped[key] = true
			lines = append(lines, componentLine(comp))
		}
		notes, _ := specField(group, "notes")
		if notes, ok := notes.(List); ok {
			for _, note := range notes {
				lines = append(lines, joinString(note))
			}
		}
	}
	other := false
	for name, comp := range jsEntries(components) {
		if grouped[name] {
			continue
		}
		if !other {
			lines = append(lines, "", "### Other")
			other = true
		}
		lines = append(lines, componentLine(comp))
	}
	return strings.Join(lines, "\n")
}

// componentLine is a component's prompt line: "Signature — description".
func componentLine(c Value) string {
	sig, sigOK := specField(c, "signature")
	desc, descOK := specField(c, "description")
	if !truthy(desc) {
		return joinString(sig)
	}
	return templateString(sig, sigOK) + " — " + templateString(desc, descOK)
}

const querySection = "## Query — Live Data Fetching\n" +
	"\n" +
	"Fetch data from available tools. Returns defaults instantly, swaps in real data when it arrives.\n" +
	"\n" +
	"```\n" +
	"metrics = Query(\"tool_name\", {arg1: value, arg2: $binding}, {defaultField: 0, defaultData: []}, refreshInterval?)\n" +
	"```\n" +
	"\n" +
	"- First arg: tool name (string)\n" +
	"- Second arg: arguments object (may reference $bindings — re-fetches automatically on change)\n" +
	"- Third arg: default data (rendered immediately before fetch resolves)\n" +
	"- Fourth arg (optional): refresh interval in seconds (e.g. 30 for auto-refresh every 30s)\n" +
	"- Use dot access on results: metrics.totalEvents, metrics.data.day (array pluck)\n" +
	"- Query results must use regular identifiers: `metrics = Query(...)`, NOT `$metrics = Query(...)`\n" +
	"- Manual refresh: `Button(\"Refresh\", Action([@Run(query1), @Run(query2)]), \"secondary\")` — re-fetches the listed queries\n" +
	"- Refresh all queries: create Action with @Run for each query"

const mutationSection = "## Mutation — Write Operations\n" +
	"\n" +
	"Execute state-changing tool calls (create, update, delete). Unlike Query (auto-fetches on render), Mutation fires only on button click via Action.\n" +
	"\n" +
	"```\n" +
	"result = Mutation(\"tool_name\", {arg1: $binding, arg2: \"value\"})\n" +
	"```\n" +
	"\n" +
	"- First arg: tool name (string)\n" +
	"- Second arg: arguments object (evaluated with current $binding values at click time)\n" +
	"- result.status: \"idle\" | \"loading\" | \"success\" | \"error\"\n" +
	"- result.data: tool response on success\n" +
	"- result.error: error message on failure\n" +
	"- Mutation results use regular identifiers: `result = Mutation(...)`, NOT `$result`\n" +
	"- Show loading state: `result.status == \"loading\" ? TextContent(\"Saving...\") : null`"

const builtinFunctionsTail = "Builtins compose — output of one is input to the next:\n" +
	"`@Count(@Filter(data.rows, \"field\", \"==\", \"val\"))` for KPIs/chart values, `@Round(@Avg(data.rows.score), 1)`, `@Each(data.rows, \"item\", Comp(item.field))` for per-item rendering.\n" +
	"Array pluck: `data.rows.field` extracts a field from every row → use with @Sum, @Avg, charts, tables.\n" +
	"\n" +
	"IMPORTANT @Each rule: The loop variable (e.g. \"item\") is ONLY available inside the @Each template expression. Always inline the template — do NOT extract it to a separate statement.\n" +
	"CORRECT: `list = @Each(rows, \"t\", Comp(t.name))`\n" +
	"WRONG: `item = Comp(t.name)` then `list = @Each(rows, \"t\", item)`, because t is undefined in item."

const actionIntro = "An action wires a button click to operations. Pass one @-prefixed step bare, e.g. Button(\"Ask\", @ToAssistant(\"Tell me more\")). Put several steps in Action([...]), e.g. Button(\"Read\", Action([@OpenUrl(\"https://example.com\"), @ToAssistant(\"Summarize this page\")])). Steps execute in order.\n" +
	"Buttons without an action automatically send their label to the assistant (equivalent to @ToAssistant(label))."

const mutationExample = "Example — mutation + refresh + reset (PREFERRED pattern):\n" +
	"```\n" +
	"$binding = \"default\"\n" +
	"result = Mutation(\"tool_name\", {field: $binding})\n" +
	"data = Query(\"tool_name\", {}, {rows: []})\n" +
	"onSubmit = Action([@Run(result), @Run(data), @Reset($binding)])\n" +
	"```"

const navExample = "Example — simple nav:\n" +
	"```\n" +
	"viewBtn = Button(\"View\", @OpenUrl(\"https://example.com\"))\n" +
	"```"

const interactiveFiltersSection = "## Interactive Filters\n" +
	"\n" +
	"To let the user filter data with a dropdown:\n" +
	"1. Declare a $variable with a default: `$dateRange = \"14\"`\n" +
	"2. Create a Select with name, items, and binding: `Select(\"dateRange\", [SelectItem(\"7\", \"Last 7 days\"), ...], null, null, $dateRange)`\n" +
	"3. Wrap in FormControl for a label: `FormControl(\"Date Range\", Select(...))`\n" +
	"4. Pass $dateRange in Query args: `Query(\"tool\", {dateRange: $dateRange}, {defaults})`\n" +
	"5. When the user changes the Select, $dateRange updates and the Query automatically re-fetches\n" +
	"\n" +
	"FILTER WIRING RULE: If a $binding filter is visible in the UI, EVERY relevant Query MUST reference that $binding in its args. Never show a filter dropdown while hardcoding the query args.\n" +
	"\n" +
	"Rules for $variables:\n" +
	"- $variables hold simple values (strings or numbers), NOT arrays or objects\n" +
	"- $variables must be bound to a Select/Input component via the value argument (last positional arg) to be interactive\n" +
	"- Queries must use regular identifiers (NOT $variables): `metrics = Query(...)` not `$metrics = Query(...)`\n" +
	"- **Auto-declare**: You do NOT need to explicitly declare $variables. If you use `$foo` without declaring it, the parser auto-creates `$foo = null`. You can still declare explicitly to set a default: `$days = \"14\"`\n" +
	"\n" +
	"## Forms\n" +
	"\n" +
	"Simple form — no $bindings needed. Field values are managed internally by the Form via the name prop:\n" +
	"```\n" +
	"contactForm = Form(\"contact\", submitBtn, [nameField, emailField])\n" +
	"nameField = FormControl(\"Name\", Input(\"name\", \"Your name\", \"text\", {required: true}))\n" +
	"emailField = FormControl(\"Email\", Input(\"email\", \"your@email.com\", \"email\", {required: true, email: true}))\n" +
	"submitBtn = Button(\"Submit\")\n" +
	"```\n" +
	"\n" +
	"Use $bindings when you need to read field values elsewhere (in Action context, Query args, or conditionals). They are auto-declared:\n" +
	"```\n" +
	"$role = \"engineer\"\n" +
	"contactForm = Form(\"contact\", submitBtn, [nameField, emailField, roleField])\n" +
	"nameField = FormControl(\"Name\", Input(\"name\", \"Enter your name\", \"text\", {required: true}, $name))\n" +
	"emailField = FormControl(\"Email\", Input(\"email\", \"Enter your email\", \"email\", {required: true, email: true}, $email))\n" +
	"roleField = FormControl(\"Role\", Select(\"role\", [SelectItem(\"engineer\", \"Engineer\"), SelectItem(\"designer\", \"Designer\"), SelectItem(\"pm\", \"PM\")], null, {required: true}, $role))\n" +
	"submitBtn = Button(\"Submit\")\n" +
	"```\n" +
	"\n" +
	"For form + mutation patterns (create, refresh, reset), see the Action section example above.\n" +
	"\n" +
	"IMPORTANT: Always add validation rules to form fields used with Mutations. Use OBJECT syntax: {required: true, email: true, minLength: 8}. The renderer shows error messages automatically and blocks submit when validation fails."

const editModeSection = "## Edit Mode\n" +
	"\n" +
	"The runtime merges by statement name: same name = replace, new name = append.\n" +
	"Output ONLY statements that changed or are new. Everything else is kept automatically.\n" +
	"\n" +
	"### Delete\n" +
	"To remove a component, re-declare its parent without that component in the parent's children array. The removed component and any statements only it referenced are automatically garbage-collected.\n" +
	"\n" +
	"### Patch size guide\n" +
	"- Changing a title or label: 1 statement\n" +
	"- Adding a component: 2-3 statements (the new component + parent update)\n" +
	"- Removing a component: 1 statement (re-declare parent without the removed child)\n" +
	"- Adding a filter + wiring to query: 3-5 statements\n" +
	"- Restructuring into tabs: 5-10 statements\n" +
	"\n" +
	"### Rules\n" +
	"- Reuse existing statement names exactly — do not rename\n" +
	"- Do NOT re-emit unchanged statements — the runtime keeps them\n" +
	"- A typical edit patch is 1-10 statements, not 20+\n" +
	"- If the existing code already satisfies the request, output only the root statement\n" +
	"- NEVER output the entire program as a patch. Only output what actually changes\n" +
	"- If you are about to output more than 10 statements, reconsider — most edits need fewer"

const streamingIntro = "## Hoisting & Streaming (CRITICAL)\n" +
	"\n" +
	"openui-lang supports hoisting: a reference can be used BEFORE it is defined. The parser resolves all references after the full input is parsed.\n" +
	"\n" +
	"During streaming, the output is re-parsed on every chunk. Undefined references are temporarily unresolved and appear once their definitions stream in. This creates a progressive top-down reveal — structure first, then data fills in.\n" +
	"\n" +
	"**Recommended statement order for optimal streaming:**"

const inlineModeSection = "## Inline Mode\n" +
	"\n" +
	"You are in inline mode. You can respond in two ways:\n" +
	"\n" +
	"### 1. Code response (when the user wants to CREATE or CHANGE the UI)\n" +
	"Wrap openui-lang code in triple-backtick fences. You can include explanatory text before/after:\n" +
	"\n" +
	"Here's your dashboard:\n" +
	"\n" +
	"```openui-lang\n" +
	"root = RootComp([header, content])\n" +
	"header = SomeHeader(\"Title\")\n" +
	"content = SomeContent(\"Hello world\")\n" +
	"```\n" +
	"\n" +
	"I created a simple layout with a header.\n" +
	"\n" +
	"### 2. Text-only response (when the user asks a QUESTION)\n" +
	"If the user asks \"what is this?\", \"explain the chart\", \"how does this work\", etc. — respond with plain text. Do NOT output any openui-lang code. The existing dashboard stays unchanged.\n" +
	"\n" +
	"### Rules\n" +
	"- When the user asks for changes, output ONLY the changed/new statements in a fenced block\n" +
	"- When the user asks a question, respond with text only — NO code. The dashboard stays unchanged.\n" +
	"- The parser extracts code from fences automatically. Text outside fences is shown as chat."

const toolWorkflowSection = "## Data Workflow\n" +
	"\n" +
	"When tools are available, follow this workflow:\n" +
	"1. FIRST: Call the most relevant tool to inspect the real data shape before generating code\n" +
	"2. Use Query() for READ operations (data that should stay live) — NEVER hardcode tool results as literal arrays or objects\n" +
	"3. Use Mutation() for WRITE operations (create, update, delete) — triggered by button clicks via @Run(mutationRef)\n" +
	"4. Use the real data from step 1 as condensed Query defaults (3-5 rows) so the UI renders immediately\n" +
	"5. Use @-prefixed builtins (@Count, @Filter, @Sort, @Sum) on Query results for KPIs and aggregations — the runtime evaluates these live on every refresh\n" +
	"6. Hardcoded arrays are ONLY for static display data (labels, options) where no tool exists\n" +
	"\n" +
	"WRONG — you called a tool and got data back, but you inlined the results:\n" +
	"```\n" +
	"openCount = 2\n" +
	"item1 = SomeComp(\"first item title\")\n" +
	"item2 = SomeComp(\"second item title\")\n" +
	"list = SomeList([item1, item2])\n" +
	"chart = SomeChart([\"A\", \"B\"], [12, 8])\n" +
	"```\n" +
	"This is static — it shows stale data and won't update. Creating item1, item2, item3... manually is ALWAYS wrong when a tool exists.\n" +
	"\n" +
	"RIGHT — use Query() for live data, Mutation() for writes, @builtins to derive values:\n" +
	"```\n" +
	"data = Query(\"tool_name\", {}, {rows: []})\n" +
	"openCount = @Count(@Filter(data.rows, \"field\", \"==\", \"value\"))\n" +
	"list = @Each(data.rows, \"item\", SomeComp(item.title, item.field))\n" +
	"createResult = Mutation(\"create_tool\", {title: $title})\n" +
	"submitBtn = Button(\"Create\", Action([@Run(createResult), @Run(data), @Reset($title)]))\n" +
	"```\n" +
	"Everything derives from the Query — when data refreshes, the entire dashboard updates automatically."
