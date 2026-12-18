package difftest

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/Aniket-508/openui-go/difftest/fixture"
	"github.com/Aniket-508/openui-go/difftest/oracle"
	ol "github.com/Aniket-508/openui-go/openui-lang"
)

// The accepted divergences from lang-core, in one place. Each is a case
// where lang-core shows JavaScript internals or duck typing, or breaks an
// explicit spec rule, and openuilang keeps the spec's values. reconcile
// rewrites the oracle's summary only at the values where a divergence
// shows, so everything around them is still compared.
//
//   - duckSteps: lang-core's Action([...]) takes any object with a `type`
//     key as a step, so an element in the list (type "element") or data such
//     as {name: "x", type: 1} becomes a bogus step, summarized as an action
//     without a name or named by the object's `name`: Action([Text("x")])
//     gives {"actions": [{"args": []}]}. openuilang keeps only plans (spec
//     §6.3). The oracle's actions that name no built-in or library action
//     are dropped.
//   - stepsData: lang-core takes any object with a `steps` array for a plan,
//     so the data {steps: [...]} summarizes as {"actions": [...]} and is
//     flattened into an Action([...]) list. openuilang keeps it as data.
//     The oracle's plan is replaced by our object where ours is that object.
//     When the program writes a `steps` key, the oracle's plan may hold
//     more actions than ours: those that ours lacks are dropped, when ours
//     are the oracle's in order.
//   - internalState: lang-core stores evaluated element and plan objects in
//     the state store as they are, so the README's `state` summary (a JSON
//     round trip) shows its ElementNode fields (typeName, componentId,
//     partial, hasDynamicProps), the raw AST of dynamic props ({k: "BinOp",
//     ...}), plan steps with raw AST and binding assignments as
//     {__reactive: "assign", target, expr}. openuilang stores the values
//     themselves: an element as {type, props} with evaluated props, a plan
//     as {steps: n}, a binding as {$binding: name}. The oracle's objects in
//     state are reduced to those shapes and still compared; an AST node is
//     read as ours. The same goes for the args of a built-in action
//     (a @ToAssistant context, a @Set value), which the upstream runner
//     leaves as they are rather than summarizing them, so both sides give
//     them as JSON.
//   - undefinedState: a state default or an object field that evaluates to
//     JavaScript's undefined (`$s = 1.` reads the missing field of `1`) is
//     left out of lang-core's `state` summary by JSON.stringify. Values have
//     no undefined in the spec (§3.1), so openuilang has null there. A key
//     the oracle's state lacks where ours is null is read as null.
//   - undefinedSort: the same undefined inside an array is moved to the end
//     by Array.prototype.sort without calling the comparator (ECMAScript
//     SortCompare), so @Sort([1., "b"], "") gives ["b", undefined] in
//     lang-core and [null, "b"] here. With @Sort in the program, an oracle
//     array that is ours with its nulls moved last is read as ours.
//   - longMixedSort: the oracle's Array.prototype.sort (js/globals.js) is
//     V8's exactly below 64 elements and a stable merge sort above, which
//     agrees with V8 for consistent comparators only. lang-core's @Sort
//     comparator is not consistent when keys mix numbers and strings
//     ("2" < "10" < "1a" < "2"); openuilang ports V8's TimSort and matches
//     Node there. With @Sort in the program, an oracle array of 64 items or
//     more holding the same items as ours in another order is read as ours
//     when the items or their fields mix numbers and strings.
//   - elementFields: lang-core's elements and plans are objects, so member
//     access on one (`t.type`, `t.props`, `[@Action([])].steps`) and @Sort /
//     @Filter field paths into one leak its ElementNode fields (type,
//     typeName, props, partial) or the plan's steps. Member access on a
//     component instance or plan is null in openuilang (spec §3.1).
//     When the program names such a field, an oracle value where ours is
//     null or absent is read as null, a scalar computed from one (`!t.props`
//     is false in lang-core and true here) is read as ours where ours is a
//     scalar too, and an oracle array that ours is an in-order part of, or
//     a reordering of, is read as ours.
//   - streamEnd: the spec requires a stream's end to equal a batch parse of
//     the whole text (spec §4), and lang-core's stream parser breaks that
//     in three ways: the end of the stream leaves a pending redefinition
//     that needed closing behind the earlier statement (spec §4, rule 7
//     completes it), its byte scanner splits statements where the batch
//     tokenizer does not (as in `A=\n$?`, whose stray $ the tokenizer
//     skips; spec §1.4 requires the same boundaries), and it closes the
//     pending statement alone, not what the whole text left open, so
//     brackets mismatched across statements leave the batch parse
//     incomplete and the stream not. Where the oracle's stream differs
//     from its batch parse, a stream is compared with the batch parse.
//   - stateRefLeak: lang-core evaluates a query's defaults without the
//     schema context, so a $name given to a bindable prop of a component in
//     them stays raw AST, {k: "StateRef", n: "$name"}. openuilang evaluates
//     it. That AST object in the oracle's tree is read as ours.
//
// Two more are known and not reconciled, since no generated program has
// shown them: an empty list in state is never the same object as itself in
// openuilang (`$l = []` then `$l == $l` is false; Go gives an empty slice
// no identity), and the upstream runner builds a new object for each read
// of a query's defaults or a mutation's result, so `q == q` is false
// there, where openuilang, like lang-core's query manager, keeps one.

// streamWant summarizes what a stream of chunks is compared with
// (streamEnd): the oracle's stream, or its batch parse of the whole text
// where the two differ.
func streamWant(o *oracle.Oracle, chunks []string) ([]byte, error) {
	stream, err := o.Stream(chunks)
	if err != nil {
		return nil, err
	}
	batch, err := o.Program(strings.Join(chunks, ""))
	if err != nil {
		return nil, err
	}
	diffs, err := fixture.Diff(batch, stream)
	if err != nil || diffs != nil {
		return batch, err
	}
	return stream, nil
}

// reconcile rewrites the oracle's summary want against ours, got, for the
// divergences above. text is the program.
func reconcile(want, got []byte, text string, lib names) ([]byte, error) {
	var w, g map[string]any
	if err := json.Unmarshal(want, &w); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(got, &g); err != nil {
		return nil, err
	}
	r := reconciler{
		stepsKey:      stepsKey.MatchString(text),
		sorts:         strings.Contains(text, "@Sort"),
		elementFields: elementField.MatchString(text),
		names:         lib,
	}
	w["root"] = r.tree(w["root"], g["root"])
	w["state"] = r.state(w["state"], g["state"])
	return json.Marshal(w)
}

var (
	// stepsKey finds an object key `steps` (stepsData).
	stepsKey = regexp.MustCompile(`[{,\s]["']?steps["']?\s*:`)
	// elementField finds a member access or a field path naming one of
	// lang-core's ElementNode or ActionPlan fields (elementFields).
	elementField = regexp.MustCompile(`(\.|\[\s*["']|["'])(type|typeName|props|partial|steps)\b`)
	// astKinds are lang-core's AST node kinds, the `k` of a node.
	astKinds = []string{
		"Arr", "Assign", "BinOp", "Bool", "Comp", "Index", "Member", "Null", "Num", "Obj",
		"Ph", "Ref", "RuntimeRef", "StateRef", "Str", "Ternary", "UnaryOp",
	}
)

// builtinActions are the built-in actions' names, whose args the summary
// gives as JSON (internalState).
var builtinActions = []string{"ToAssistant", "OpenUrl", "Set", "Reset", "Run"}

// names are the library's component and action names, the built-in actions
// among them.
type names struct {
	components, actions []string
}

func libraryNames(lib *ol.Library) names {
	n := names{
		components: lib.ComponentNames(),
		actions:    slices.Clone(builtinActions),
	}
	spec, _ := lib.Spec().(*ol.Map)
	schema, _ := spec.Get("schema")
	sm, _ := schema.(*ol.Map)
	actions, _ := sm.Get("actions")
	if am, ok := actions.(*ol.Map); ok {
		n.actions = append(n.actions, am.Keys()...)
	}
	return n
}

type reconciler struct {
	stepsKey, sorts, elementFields bool
	names
}

// tree walks the oracle's tree value w beside ours, g.
func (r reconciler) tree(w, g any) any {
	if r.elementFields && (g == nil && r.leaked(w) || scalar(w) && scalar(g)) {
		return g
	}
	switch w := w.(type) {
	case []any:
		gl, _ := g.([]any)
		if r.reordered(w, gl) || r.elementFields && inOrderPart(gl, w) {
			return gl
		}
		for i := range w {
			w[i] = r.tree(w[i], at(gl, i))
		}
	case map[string]any:
		if _, ok := w["n"].(string); ok && w["k"] == "StateRef" && len(w) == 2 {
			return g // stateRefLeak
		}
		gm, _ := g.(map[string]any)
		if actions, ok := w[planActions].([]any); ok && len(w) == 1 {
			if ours, ok := planOf(gm); ok {
				w[planActions] = r.tree(r.steps(actions, ours), ours)
				return w
			}
			if steps, ok := gm["steps"].([]any); ok && len(steps) == len(actions) {
				return gm // stepsData
			}
		}
		for k, v := range w {
			gv, ok := gm[k]
			if w[k] = r.tree(v, gv); w[k] == nil && v != nil && !ok {
				delete(w, k) // an element prop ours drops as null
			}
		}
	}
	return w
}

// leaked reports whether w can be a field of lang-core's ElementNode or
// ActionPlan: its type "element", its typeName, its partial flag, its props
// or the plan's steps.
func (r reconciler) leaked(w any) bool {
	switch w := w.(type) {
	case string:
		return w == "element" || slices.Contains(r.components, w)
	case bool, map[string]any, []any:
		return true
	}
	return false
}

// scalar reports whether v is null, a boolean, a number or a string.
func scalar(v any) bool {
	switch v.(type) {
	case nil, bool, float64, string:
		return true
	}
	return false
}

// reordered reports whether the oracle's array w is ours, g, in another
// order that undefinedSort, longMixedSort or elementFields explain.
func (r reconciler) reordered(w, g []any) bool {
	if !r.sorts || g == nil || len(w) != len(g) {
		return false
	}
	w = r.known(w).([]any)
	if fixture.Same(w, g) || !sameItems(w, g) {
		return false
	}
	return fixture.Same(w, nullsLast(g)) || len(g) >= 64 && mixedKeys(g) || r.elementFields
}

// known returns a copy of the oracle's value w with its plans holding only
// the actions that name one (duckSteps), to compare it with ours out of
// place.
func (r reconciler) known(w any) any {
	switch w := w.(type) {
	case []any:
		out := make([]any, len(w))
		for i, x := range w {
			out[i] = r.known(x)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(w))
		for k, x := range w {
			out[k] = r.known(x)
		}
		if _, ok := w[planActions].([]any); ok && len(w) == 1 {
			out[planActions] = r.named(out[planActions].([]any))
		}
		return out
	}
	return w
}

// sameItems reports whether a and b hold the same items, counted.
func sameItems(a, b []any) bool {
	used := make([]bool, len(b))
	for _, x := range a {
		i := slices.IndexFunc(b, func(y any) bool { return fixture.Same(x, y) })
		for i >= 0 && used[i] {
			j := slices.IndexFunc(b[i+1:], func(y any) bool { return fixture.Same(x, y) })
			if j < 0 {
				return false
			}
			i += 1 + j
		}
		if i < 0 {
			return false
		}
		used[i] = true
	}
	return true
}

// nullsLast returns xs with its nulls moved to the end.
func nullsLast(xs []any) []any {
	out := make([]any, 0, len(xs))
	for _, x := range xs {
		if x != nil {
			out = append(out, x)
		}
	}
	return append(out, make([]any, len(xs)-len(out))...)
}

// mixedKeys reports whether the items, or the fields of object items, mix
// numbers and strings, which no consistent comparator orders.
func mixedKeys(xs []any) bool {
	var num, str bool
	note := func(v any) {
		switch v.(type) {
		case float64:
			num = true
		case string:
			str = true
		}
	}
	for _, x := range xs {
		note(x)
		if m, ok := x.(map[string]any); ok {
			for _, v := range m {
				note(v)
			}
		}
	}
	return num && str
}

// inOrderPart reports whether part's items appear in whole in order, as
// a filter keeps them.
func inOrderPart(part, whole []any) bool {
	if part == nil || len(part) >= len(whole) {
		return false
	}
	i := 0
	for _, x := range whole {
		if i < len(part) && fixture.Same(part[i], x) {
			i++
		}
	}
	return i == len(part)
}

// steps rewrites the oracle's actions against ours: without the bogus
// ones (duckSteps), and with a `steps` key in the program, without those
// that steps of data added (stepsData) when ours are the rest in order.
func (r reconciler) steps(actions, ours []any) []any {
	actions = r.named(actions)
	for i, a := range actions {
		r.builtinArgs(a, at(ours, i))
	}
	if !r.stepsKey || len(ours) >= len(actions) {
		return actions
	}
	kept := make([]any, 0, len(ours))
	for _, a := range actions {
		if len(kept) < len(ours) && fixture.Same(r.tree(a, ours[len(kept)]), ours[len(kept)]) {
			kept = append(kept, a)
		}
	}
	if len(kept) < len(ours) {
		return actions
	}
	return kept
}

// builtinArgs rewrites the args of the oracle's built-in action w against
// ours, g, as state is (internalState).
func (r reconciler) builtinArgs(w, g any) {
	wm, _ := w.(map[string]any)
	gm, _ := g.(map[string]any)
	if name, _ := wm["action"].(string); slices.Contains(builtinActions, name) && gm["action"] == name {
		wm["args"] = r.state(wm["args"], gm["args"])
	}
}

// named returns the oracle's actions that name a built-in or library
// action (duckSteps).
func (r reconciler) named(actions []any) []any {
	out := make([]any, 0, len(actions))
	for _, a := range actions {
		m, _ := a.(map[string]any)
		if name, ok := m["action"].(string); ok && slices.Contains(r.actions, name) {
			out = append(out, a)
		}
	}
	return out
}

// planOf reports whether our summary g is a plan, and its actions.
func planOf(g map[string]any) ([]any, bool) {
	actions, ok := g[planActions].([]any)
	return actions, ok && len(g) == 1
}

// state rewrites lang-core's internal objects (internalState) and missing
// undefined values (undefinedState) in the oracle's state summary.
func (r reconciler) state(w, g any) any {
	switch w := w.(type) {
	case []any:
		gl, _ := g.([]any)
		for i := range w {
			w[i] = r.state(w[i], at(gl, i))
		}
	case map[string]any:
		gm, _ := g.(map[string]any)
		if name, ok := w["typeName"].(string); ok && w["type"] == "element" && gm["type"] == name {
			return map[string]any{"type": name, "props": r.state(w["props"], gm["props"])}
		}
		if steps, ok := w["steps"].([]any); ok && len(w) == 1 {
			if n, ok := gm["steps"].(float64); ok && len(gm) == 1 && int(n) == len(steps) {
				return gm
			}
		}
		if w["__reactive"] == "assign" && w["target"] == gm["$binding"] {
			return gm
		}
		if k, ok := w["k"].(string); ok && slices.Contains(astKinds, k) {
			return g
		}
		for k, v := range gm {
			if _, ok := w[k]; !ok && v == nil {
				w[k] = nil
			}
		}
		for k, v := range w {
			w[k] = r.state(v, gm[k])
		}
	}
	return w
}

func at(xs []any, i int) any {
	if i < len(xs) {
		return xs[i]
	}
	return nil
}
