package openuilang

// builtinDef names a built-in function or action and its params, in prompt
// order.
type builtinDef struct {
	name   string
	params []string
}

// builtinFunctions are the built-in functions of spec §3.4.
var builtinFunctions = []builtinDef{
	{"Count", []string{"array"}},
	{"First", []string{"array"}},
	{"Last", []string{"array"}},
	{"Sum", []string{"numbers"}},
	{"Avg", []string{"numbers"}},
	{"Min", []string{"numbers"}},
	{"Max", []string{"numbers"}},
	{"Sort", []string{"array", "field", "direction"}},
	{"Filter", []string{"array", "field", "operator", "value"}},
	{"Round", []string{"number", "decimals"}},
	{"Abs", []string{"number"}},
	{"Floor", []string{"number"}},
	{"Ceil", []string{"number"}},
	{"Each", []string{"array", "varName", "template"}},
}

// builtinActions are the built-in actions of spec §6.3.
var builtinActions = []builtinDef{
	{"Run", []string{"ref"}},
	{"ToAssistant", []string{"message", "context"}},
	{"OpenUrl", []string{"url"}},
	{"Set", []string{"variable", "value"}},
	{"Reset", []string{"variable"}},
}

// isBuiltin reports a built-in function, a built-in action, or Action.
func isBuiltin(name string) bool {
	if name == "Action" {
		return true
	}
	for _, list := range [...][]builtinDef{builtinFunctions, builtinActions} {
		for _, b := range list {
			if b.name == name {
				return true
			}
		}
	}
	return false
}

// isReserved reports the statement forms Query and Mutation.
func isReserved(name string) bool { return name == "Query" || name == "Mutation" }

// IsReserved reports whether name has a meaning of its own in OpenUI Lang:
// a built-in function or action (spec §3.4, §6.3), Action, Query or
// Mutation. A component of that name could never be called, so a library
// should refuse it.
func IsReserved(name string) bool { return isBuiltin(name) || isReserved(name) }

// isLazyBuiltin reports a built-in that reads its args unevaluated.
func isLazyBuiltin(name string) bool {
	switch name {
	case "Each", "Run", "Set", "Reset", "Action":
		return true
	}
	return false
}
