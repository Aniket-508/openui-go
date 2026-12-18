package difftest

import (
	"encoding/json"
	"slices"
	"strings"

	ol "github.com/Aniket-508/openui-go/openui-lang"
)

// summarize is the Go side of the oracle: the canonical Level-1 summary of
// openui-lang/testdata/fixtures/1.0/README.md ("How the tree is summarized")
// for a program at stream end, built from openuilang's exported API only.
// The tree is evaluated as the fixture runner does: the stream is over and
// no fetch has answered yet, so a query reads its defaults and a mutation
// is idle. statements, when not nil, is added as editing cases do.
func summarize(p *ol.Program, lib *ol.Library, statements []string) []byte {
	rt := ol.NewRuntime(lib)
	rt.Functions = map[string]ol.Function{"Upper": upper}
	rt.SetProgram(p, false)
	tree, runtime := rt.Tree()
	var root any
	if tree != nil {
		root = summarizeValue(rt, tree)
	}
	problems := append(append(make([]ol.Problem, 0, len(p.Errors)+len(runtime)), p.Errors...), runtime...)
	errs := make([]any, len(problems))
	for i := range problems {
		pr := &problems[i]
		e := map[string]any{"code": pr.Code}
		if pr.StatementID != "" {
			e["statementId"] = pr.StatementID
		}
		errs[i] = e
	}
	out := map[string]any{
		"root":         root,
		"errors":       errs,
		"errorObjects": problems,
		"unresolved":   nonNil(p.Unresolved),
		"orphans":      nonNil(p.Orphans),
		"incomplete":   p.Incomplete,
		"state":        json.RawMessage(ol.MarshalJSON(p.State)),
	}
	if statements != nil {
		out["statements"] = statements
	}
	b, err := json.Marshal(out)
	if err != nil {
		panic(err)
	}
	return b
}

func nonNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

// upper implements the fixture library's @Upper(text) as the oracle does:
// String(text ?? "").toUpperCase(). Its params schema makes text a string.
func upper(args *ol.Map) (ol.Value, error) {
	text, _ := args.Get("text")
	s, _ := text.(ol.String)
	return ol.String(strings.ToUpper(string(s))), nil
}

// summarizeValue summarizes an evaluated value: a component is
// {type, props} without null props, a plan {"actions": [{action, args}]}
// from [ol.Runtime.Actions], a binding {"$binding": name}. Like the oracle
// it drops a prop before JSON, so a NaN prop stays as null.
func summarizeValue(rt *ol.Runtime, v ol.Value) any {
	switch v := v.(type) {
	case ol.List:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = summarizeValue(rt, x)
		}
		return out
	case *ol.Element:
		props := make(map[string]any, v.Props.Len())
		for k, pv := range v.Props.All() {
			if pv != nil {
				props[k] = summarizeValue(rt, pv)
			}
		}
		return map[string]any{"type": v.Name, "props": props}
	case *ol.Plan:
		actions := make([]any, 0, v.Len())
		for _, a := range rt.Actions(v) {
			// A built-in action's args are as they are, as JSON, as the
			// upstream runner gives them; a library action's are summarized.
			var args any
			if slices.Contains(builtinActions, a.Name) {
				args = jsonOf(a.Args)
			} else {
				args = summarizeValue(rt, a.Args)
			}
			actions = append(actions, map[string]any{"action": a.Name, "args": args})
		}
		return map[string]any{planActions: actions}
	case ol.Binding:
		return map[string]any{"$binding": string(v)}
	case *ol.Map:
		out := make(map[string]any, v.Len())
		for k, x := range v.All() {
			out[k] = summarizeValue(rt, x)
		}
		return out
	case nil:
		return nil
	}
	// Scalars: JSON.stringify's spelling (NaN and infinities are null).
	return jsonOf(v)
}

// jsonOf is v through JSON.stringify and JSON.parse.
func jsonOf(v ol.Value) any {
	var x any
	if err := json.Unmarshal(ol.MarshalJSON(v), &x); err != nil {
		panic(err)
	}
	return x
}

// planActions is the key of a plan's summary.
const planActions = "actions"
