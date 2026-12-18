package openuilang

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The Level 2 conformance cases of testdata/fixtures/1.0 (spec Appendix B):
// each interactions.json replayed through a Runtime with test renderers for
// Form, Input and Button, as the fixtures' README and lang-core's
// renderer/__tests__/conformance.interactions.test.ts do.

func TestInteractionFixtures(t *testing.T) {
	lib := fixtureLibrary(t)
	cases, err := filepath.Glob(filepath.Join(fixtureDir, "*", "*", "interactions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 12 {
		t.Fatalf("found %d interaction cases, want 12", len(cases))
	}
	for _, path := range cases {
		dir := filepath.Dir(path)
		t.Run(filepath.Base(filepath.Dir(dir))+"/"+filepath.Base(dir), func(t *testing.T) {
			program := readFile(t, filepath.Join(dir, "input.oui"))
			spec, err := ParseJSON([]byte(readFile(t, path)))
			if err != nil {
				t.Fatal(err)
			}
			for _, diff := range replay(t, lib, program, spec.(*Map)) {
				t.Error(diff)
			}
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// testHost carries out a runtime's effects as the fixtures' runner does:
// tools answer from a table, and events and tool calls are recorded.
type testHost struct {
	rt     *Runtime
	tools  *Map
	events []Event
	calls  List
}

func (h *testHost) run(effects []Effect) {
	for len(effects) > 0 {
		e := effects[0]
		effects = effects[1:]
		switch e := e.(type) {
		case FetchEffect:
			result, ok := h.tools.Get(e.Tool)
			if !ok {
				effects = append(effects, h.rt.Deliver(e.ID, nil, ToolNotFoundError{Tools: h.tools.Keys()}, time.Time{})...)
				continue
			}
			call := NewMap(2)
			call.Set("tool", String(e.Tool))
			call.Set("args", e.Args)
			h.calls = append(h.calls, call)
			effects = append(effects, h.rt.Deliver(e.ID, result, nil, time.Time{})...)
		case EventEffect:
			h.events = append(h.events, e.Event)
		case RedrawEffect, WakeEffect:
			// The runner draws on demand and keeps no time.
		}
	}
}

// replay runs one case and returns how it differs from what it expects.
func replay(t *testing.T, lib *Library, program string, spec *Map) []string {
	t.Helper()
	steps, _ := spec.Get("interactions")
	expected, _ := spec.Get("expected")
	h := &testHost{rt: NewRuntime(lib), tools: NewMap(0)}
	h.rt.Functions = map[string]Function{"Upper": func(args *Map) (Value, error) {
		v, _ := args.Get("text")
		return String(strings.ToUpper(text(v))), nil
	}}
	// Tool steps before the first user step apply before the program mounts.
	list := steps.(List)
	i := 0
	for ; i < len(list); i++ {
		tool, ok := list[i].(*Map).Get("tool")
		if !ok {
			break
		}
		result, _ := list[i].(*Map).Get("result")
		h.tools.Set(text(tool), result)
	}
	h.run(h.rt.SetProgram(Parse(program, lib), false))

	var diffs []string
	for ; i < len(list); i++ {
		s := list[i].(*Map)
		if tool, ok := s.Get("tool"); ok {
			result, _ := s.Get("result")
			h.tools.Set(text(tool), result)
			continue
		}
		root, _ := h.rt.Tree()
		clicks, inputs := handlersOf(h.rt, root)
		if typed, ok := s.Get("type"); ok {
			args := typed.(List)
			input := inputs[text(args[0])]
			if input == nil {
				return append(diffs, "nothing rendered for "+text(args[0]))
			}
			h.run(input(text(args[1])))
			continue
		}
		id, _ := s.Get("click")
		click := clicks[text(id)]
		if click == nil {
			return append(diffs, "nothing rendered for "+text(id))
		}
		h.run(click())
	}
	return append(diffs, h.compare(expected.(*Map))...)
}

func (h *testHost) compare(expected *Map) []string {
	var diffs []string
	// Each expected event is compared on the keys it lists; null means
	// absent or null.
	wantEvents, _ := expected.Get("events")
	want, _ := wantEvents.(List)
	got := make(List, len(h.events))
	for k, e := range h.events {
		b, _ := e.MarshalJSON()
		got[k], _ = ParseJSON(b)
	}
	ok := len(want) == len(got)
	for k := 0; ok && k < len(want); k++ {
		for key, v := range want[k].(*Map).All() {
			g, _ := got[k].(*Map).Get(key)
			ok = ok && Equal(v, g)
		}
	}
	if !ok {
		diffs = append(diffs, "events: expected "+string(MarshalJSON(want))+", got "+string(MarshalJSON(got)))
	}
	wantState, _ := expected.Get("state")
	wantStateMap, _ := wantState.(*Map)
	state := h.rt.State()
	for key, v := range wantStateMap.All() {
		if g, _ := state.Get(key); !Equal(v, g) {
			diffs = append(diffs, "state "+key+": expected "+string(MarshalJSON(v))+", got "+string(MarshalJSON(g)))
		}
	}
	// Consecutive identical calls count once.
	calls := slices.CompactFunc(h.calls, Equal)
	if wantCalls, ok := expected.Get("toolCalls"); ok && !Equal(wantCalls, calls) {
		diffs = append(diffs, "toolCalls: expected "+string(MarshalJSON(wantCalls))+", got "+string(MarshalJSON(calls)))
	}
	return diffs
}

// handlersOf walks the tree as the fixtures' test renderers draw it: Form
// draws its children under its name, Input and Button take input by
// statement name, and any other component draws all its props.
func handlersOf(rt *Runtime, root *Element) (clicks map[string]func() []Effect, inputs map[string]func(string) []Effect) {
	clicks = make(map[string]func() []Effect)
	inputs = make(map[string]func(string) []Effect)
	var visit func(v Value, form string)
	visit = func(v Value, form string) {
		switch v := v.(type) {
		case List:
			for _, item := range v {
				visit(item, form)
			}
			return
		case *Element:
			switch v.Name {
			case "Form":
				visit(v.Prop("children"), text(v.Prop("name")))
			case "Input":
				name := text(v.Prop("name"))
				inputs[v.Statement] = func(s string) []Effect {
					if b, ok := v.Prop("value").(Binding); ok {
						return rt.SetState(string(b), String(s))
					}
					return rt.SetField(form, "input", name, String(s))
				}
			case "Button":
				plan, _ := v.Prop("action").(*Plan)
				clicks[v.Statement] = func() []Effect { return press(rt, text(v.Prop("label")), form, plan) }
			default:
				for _, p := range v.Props.All() {
					visit(p, form)
				}
			}
		}
	}
	visit(root, "")
	return clicks, inputs
}

// press clicks a button as the reference library's primary button does
// (react-ui's genui-lib Button): in a form, an action that sends something
// validates the form first, and does nothing unless every field passes.
func press(rt *Runtime, label, form string, plan *Plan) []Effect {
	if form != "" && submits(plan) && len(rt.Validate(form)) > 0 {
		return nil
	}
	return rt.Act(label, form, plan)
}

// submits reports an action that sends something: the default action,
// @ToAssistant, a library action or a mutation @Run.
func submits(plan *Plan) bool {
	if plan == nil {
		return true
	}
	for _, s := range plan.steps {
		switch s := s.(type) {
		case toAssistantStep, customStep:
			return true
		case runStep:
			if s.mutation {
				return true
			}
		case openURLStep, setStep, resetStep:
		}
	}
	return false
}
