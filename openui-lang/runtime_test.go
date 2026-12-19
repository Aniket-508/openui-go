package openuilang

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// page is a mounted program for the runtime tests, on the fixtures'
// library.
type testPage struct {
	t  *testing.T
	rt *Runtime
}

func mount(t *testing.T, src string) testPage {
	t.Helper()
	rt := NewRuntime(fixtureLibrary(t))
	rt.SetProgram(Parse(src, rt.lib), false)
	return testPage{t, rt}
}

// element finds the element written as statement id in the tree.
func (p testPage) element(id string) *Element {
	p.t.Helper()
	root, _ := p.rt.Tree()
	var found *Element
	var visit func(v Value)
	visit = func(v Value) {
		switch v := v.(type) {
		case List:
			for _, item := range v {
				visit(item)
			}
		case *Element:
			if v.Statement == id {
				found = v
				return
			}
			for _, x := range v.Props.All() {
				visit(x)
			}
		}
	}
	visit(root)
	if found == nil {
		p.t.Fatalf("no element %s in the tree", id)
	}
	return found
}

// click clicks the Button written as statement id, in form.
func (p testPage) click(id, form string) []Effect {
	p.t.Helper()
	el := p.element(id)
	plan, _ := el.Prop("action").(*Plan)
	return press(p.rt, text(el.Prop("label")), form, plan)
}

// show returns the text a Text written as statement id shows.
func (p testPage) show(id string) string {
	p.t.Helper()
	return string(MarshalJSON(p.element(id).Prop("text")))
}

func (p testPage) state(name string) Value {
	v, _ := p.rt.State().Get(name)
	return v
}

func fetches(effects []Effect) []FetchEffect {
	var out []FetchEffect
	for _, e := range effects {
		if f, ok := e.(FetchEffect); ok {
			out = append(out, f)
		}
	}
	return out
}

func events(effects []Effect) []Event {
	var out []Event
	for _, e := range effects {
		if ev, ok := e.(EventEffect); ok {
			out = append(out, ev.Event)
		}
	}
	return out
}

func eventJSON(t *testing.T, e Event) string {
	t.Helper()
	b, err := e.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func onlyFetch(t *testing.T, effects []Effect) FetchEffect {
	t.Helper()
	f := fetches(effects)
	if len(f) != 1 {
		t.Fatalf("fetches = %+v, want one", f)
	}
	return f[0]
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestQueriesWaitForStreamEnd(t *testing.T) {
	lib := fixtureLibrary(t)
	src := "root = Stack([Metric(\"Open\", @Count(t.rows))])\nt = Query(\"list\", {}, {rows: [1, 2]})\n"
	rt := NewRuntime(lib)
	s := NewStream(lib)
	for i := range len(src) {
		if f := fetches(rt.SetProgram(s.Push(src[i:i+1]), true)); len(f) > 0 {
			t.Fatalf("fetched while streaming: %+v", f)
		}
	}
	if f := fetches(rt.SetProgram(s.End(), true)); len(f) > 0 {
		t.Fatalf("fetched before the stream ended: %+v", f)
	}
	if got := onlyFetch(t, rt.EndStream()); got.Tool != "list" || got.Statement != "t" {
		t.Errorf("fetch = %+v", got)
	}
	// Ending again, or a parse of the same text, asks nothing new.
	if f := fetches(rt.EndStream()); len(f) > 0 {
		t.Errorf("fetched again: %+v", f)
	}
	if f := fetches(rt.SetProgram(Parse(src, lib), false)); len(f) > 0 {
		t.Errorf("fetched again on the same program: %+v", f)
	}
}

func TestSetEvaluatesWhenRun(t *testing.T) {
	p := mount(t, `$n = 1
$m = 0
root = Stack([b])
b = Button("Go", Action([@Set($n, $n + 1), @Set($m, $n * 2)]))
`)
	p.click("b", "")
	if n, m := p.state("$n"), p.state("$m"); n != Number(2) || m != Number(4) {
		t.Errorf("$n = %v, $m = %v; want 2 and 4", n, m)
	}
	p.click("b", "")
	if n, m := p.state("$n"), p.state("$m"); n != Number(3) || m != Number(6) {
		t.Errorf("second click: $n = %v, $m = %v; want 3 and 6", n, m)
	}
}

const mutationPage = `$title = "Bug"
root = Stack([create, status, made])
status = Text("" + create2.status + ":" + create2.error)
made = Text("" + create2.data.id)
create2 = Mutation("createTicket", {title: $title})
create = Button("Create", Action([@Run(create2), @ToAssistant("Created")]))
`

func TestMutationLifecycle(t *testing.T) {
	tests := []struct {
		name       string
		result     Value
		err        error
		wantStatus string
		wantEvents int
	}{
		{"success", jsonValue(t, `{"id": 7}`), nil, `"success:"`, 1},
		{"failure", nil, errors.New("boom"), `"error:boom"`, 0},
		{"tool not found", nil, ToolNotFoundError{}, `"error:openuilang: tool not found; no tools available"`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mount(t, mutationPage)
			if got := p.show("status"); got != `"idle:"` {
				t.Errorf("before: status = %s", got)
			}
			f := onlyFetch(t, p.click("create", ""))
			if !f.Mutation || f.Tool != "createTicket" || string(MarshalJSON(f.Args)) != `{"title":"Bug"}` {
				t.Errorf("fetch = %+v", f)
			}
			if got := p.show("status"); got != `"loading:"` {
				t.Errorf("running: status = %s", got)
			}
			out := p.rt.Deliver(f.ID, tt.result, tt.err, t0)
			if got := p.show("status"); got != tt.wantStatus {
				t.Errorf("after: status = %s, want %s", got, tt.wantStatus)
			}
			// The rest of the action runs only after a success (spec §6.3).
			if got := len(events(out)); got != tt.wantEvents {
				t.Errorf("events = %d, want %d", got, tt.wantEvents)
			}
		})
	}
}

func TestLateMutationAfterEdit(t *testing.T) {
	for _, tt := range []struct {
		name, edit string
	}{
		{"removed", `root = Stack([])`},
		{"different tool", strings.Replace(mutationPage, "createTicket", "archiveTicket", 1)},
		{"different arguments", strings.Replace(mutationPage, "title: $title", `title: "Another"`, 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := mount(t, mutationPage)
			old := onlyFetch(t, p.click("create", ""))
			p.rt.SetProgram(Parse(tt.edit, p.rt.lib), false)
			if out := p.rt.Deliver(old.ID, String("late"), nil, t0); len(out) != 0 {
				t.Fatalf("obsolete mutation resumed its action: %+v", out)
			}
			if tt.name != "removed" {
				if got := p.show("status"); got != `"idle:"` {
					t.Fatalf("replacement status = %s", got)
				}
				next := onlyFetch(t, p.click("create", ""))
				if out := p.rt.Deliver(next.ID, nil, nil, t0); len(events(out)) != 1 {
					t.Fatalf("replacement did not finish: %+v", out)
				}
			}
		})
	}
}

func TestUnchangedMutationSurvivesReparse(t *testing.T) {
	p := mount(t, mutationPage)
	f := onlyFetch(t, p.click("create", ""))
	p.rt.SetProgram(Parse(mutationPage, p.rt.lib), false)
	if out := p.rt.Deliver(f.ID, nil, nil, t0); len(events(out)) != 1 {
		t.Fatalf("unchanged action did not finish: %+v", out)
	}
}

func TestMutationDataVisible(t *testing.T) {
	p := mount(t, mutationPage)
	f := onlyFetch(t, p.click("create", ""))
	p.rt.Deliver(f.ID, jsonValue(t, `{"id": 7}`), nil, t0)
	if got := p.show("made"); got != `"7"` {
		t.Errorf("made = %s, want 7", got)
	}
}

func TestMutationRunWhileLoadingRejected(t *testing.T) {
	p := mount(t, mutationPage)
	first := onlyFetch(t, p.click("create", ""))
	second := p.click("create", "")
	if len(fetches(second)) != 0 || len(events(second)) != 0 {
		t.Errorf("a second run while loading did %+v", second)
	}
	out := p.rt.Deliver(first.ID, nil, nil, t0)
	if len(events(out)) != 1 {
		t.Errorf("the first run's action did not finish: %+v", out)
	}
	if len(fetches(p.click("create", ""))) != 1 {
		t.Error("a run after the answer was rejected")
	}
}

func TestToolNotFoundProblem(t *testing.T) {
	for _, err := range []error{ToolNotFoundError{Tools: []string{"a", "b"}}, &ToolNotFoundError{Tools: []string{"a", "b"}}, fmt.Errorf("wrapped: %w", ToolNotFoundError{Tools: []string{"a", "b"}})} {
		if !errors.Is(err, ErrToolNotFound) {
			t.Errorf("errors.Is(%v, ErrToolNotFound) = false", err)
		}
		lib := fixtureLibrary(t)
		rt := NewRuntime(lib)
		f := onlyFetch(t, rt.SetProgram(Parse("root = Stack([Metric(\"N\", @Count(q.rows))])\nq = Query(\"list\", {}, {rows: []})\n", lib), false))
		rt.Deliver(f.ID, nil, err, t0)
		probs := rt.Problems()
		if len(probs) != 1 {
			t.Fatalf("problems = %+v", probs)
		}
		got := probs[0]
		if got.Code != "tool-not-found" || got.Source != SourceQuery || got.StatementID != "q" || got.ToolName != "list" || got.Hint != "Available tools: a, b" {
			t.Errorf("problem = %+v", got)
		}
	}
}

func TestRunQueryNeverStops(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	first := onlyFetch(t, rt.SetProgram(Parse(`root = Stack([b, Metric("N", @Count(q.rows))])
q = Query("list", {}, {rows: []})
b = Button("Reload", Action([@Run(q), @ToAssistant("Reloaded")]))
`, lib), false))
	p := testPage{t, rt}
	out := p.click("b", "")
	// The first fetch is in flight: the @Run asks again after it.
	if len(events(out)) != 1 || len(fetches(out)) != 0 {
		t.Fatalf("click = %+v", out)
	}
	f := onlyFetch(t, p.rt.Deliver(first.ID, jsonValue(t, `{"rows": [1]}`), nil, t0))
	if f.Statement != "q" {
		t.Errorf("refetch = %+v", f)
	}
	// A failed query does not stop the next click's action either.
	p.rt.Deliver(f.ID, nil, errors.New("down"), t0)
	out = p.click("b", "")
	if len(fetches(out)) != 1 || len(events(out)) != 1 {
		t.Errorf("click after a failure = %+v", out)
	}
}

const filterPage = `$status = "open"
root = Stack([Metric("N", @Count(t.rows))])
t = Query("list", {status: $status}, {rows: []})
`

func TestStaleQueryResultDiscarded(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	open := onlyFetch(t, rt.SetProgram(Parse(filterPage, lib), false))
	rt.Deliver(open.ID, jsonValue(t, `{"rows": [1]}`), nil, t0)

	closedA := onlyFetch(t, rt.SetState("$status", String("closed")))
	if loading, refetching := rt.QueryStatus("t"); !loading || !refetching {
		t.Errorf("QueryStatus = %v, %v; want loading and refetching", loading, refetching)
	}
	// While the new args load, the previous result stays (spec §6.1).
	if got := rows(rt); got != 1 {
		t.Errorf("rows while loading = %d, want 1", got)
	}
	doneA := onlyFetch(t, rt.SetState("$status", String("done")))
	rt.Deliver(closedA.ID, jsonValue(t, `{"rows": [1, 2]}`), nil, t0)
	if got := rows(rt); got != 1 {
		t.Errorf("rows after a stale answer = %d, want 1", got)
	}
	rt.Deliver(doneA.ID, jsonValue(t, `{"rows": [1, 2, 3]}`), nil, t0)
	if got := rows(rt); got != 3 {
		t.Errorf("rows after the current answer = %d, want 3", got)
	}
	if loading, _ := rt.QueryStatus("t"); loading {
		t.Error("still loading")
	}
}

// rows returns how many rows query t shows.
func rows(rt *Runtime) int {
	v, _ := page{rt, newBudget()}.result("t").(*Map).Get("rows")
	l, _ := v.(List)
	return len(l)
}

func TestQueryReadingQueryWaits(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	src := `root = Stack([Metric("N", @Count(b.rows))])
a = Query("user", {}, null)
b = Query("orders", {user: a.id}, {rows: []})
`
	f := onlyFetch(t, rt.SetProgram(Parse(src, lib), false))
	if f.Statement != "a" {
		t.Fatalf("fetch = %+v, want a first", f)
	}
	if loading, _ := rt.QueryStatus("b"); !loading {
		t.Error("b, waiting on a loading query, is not loading")
	}
	g := onlyFetch(t, rt.Deliver(f.ID, jsonValue(t, `{"id": 9}`), nil, t0))
	if g.Statement != "b" || string(MarshalJSON(g.Args)) != `{"user":9}` {
		t.Errorf("then fetch = %+v", g)
	}
}

func TestQueryDefaultsTrackDeliveredResults(t *testing.T) {
	p := testPage{t, NewRuntime(fixtureLibrary(t))}
	src := `root = Stack([label])
label = Text(a.name)
a = Query("slow", {}, {name: b.name})
b = Query("fast", {}, {name: "loading"})`
	fs := fetches(p.rt.SetProgram(Parse(src, p.rt.lib), false))
	if len(fs) != 2 || p.show("label") != `"loading"` {
		t.Fatalf("initial fetches = %+v, label = %s", fs, p.show("label"))
	}
	if out := p.rt.Deliver(fs[1].ID, jsonValue(t, `{"name":"ready"}`), nil, t0); len(fetches(out)) != 0 {
		t.Errorf("reading a default triggered another fetch: %+v", out)
	}
	if got := p.show("label"); got != `"ready"` {
		t.Errorf("stale default: %s", got)
	}
}

func TestRefreshSharedQuery(t *testing.T) {
	lib := fixtureLibrary(t)
	src := `root = Stack([Text(a.name), Text(b.name)])
a = Query("same", {}, {})
b = Query("same", {}, {})`
	rt := NewRuntime(lib)
	first := onlyFetch(t, rt.SetProgram(Parse(src, lib), false))
	rt.Deliver(first.ID, nil, nil, t0)
	f := onlyFetch(t, rt.Refresh())
	if out := rt.Deliver(f.ID, nil, nil, t0); len(fetches(out)) != 0 {
		t.Errorf("one refresh started a second fetch: %+v", out)
	}
	f = onlyFetch(t, rt.Refresh())
	if out := rt.Refresh(); len(fetches(out)) != 0 {
		t.Fatalf("refresh did not wait for in-flight fetch: %+v", out)
	}
	next := onlyFetch(t, rt.Deliver(f.ID, nil, nil, t0))
	if out := rt.Deliver(next.ID, nil, nil, t0); len(fetches(out)) != 0 {
		t.Errorf("queued refresh ran twice: %+v", out)
	}
}

func TestRunSharedQueryOnce(t *testing.T) {
	p := testPage{t, NewRuntime(fixtureLibrary(t))}
	src := `root = Stack([button])
button = Button("Reload", Action([@Run(a), @Run(b)]))
a = Query("same", {}, {})
b = Query("same", {}, {})`
	first := onlyFetch(t, p.rt.SetProgram(Parse(src, p.rt.lib), false))
	p.rt.Deliver(first.ID, nil, nil, t0)
	f := onlyFetch(t, p.click("button", ""))
	if out := p.rt.Deliver(f.ID, nil, nil, t0); len(fetches(out)) != 0 {
		t.Errorf("shared action fetched again: %+v", out)
	}
}

func TestQueuedRefreshWaitsForStream(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	prog := Parse(filterPage, lib)
	f := onlyFetch(t, rt.SetProgram(prog, false))
	rt.Refresh()
	rt.SetProgram(prog, true)
	if out := rt.Deliver(f.ID, nil, nil, t0); len(fetches(out)) != 0 {
		t.Fatalf("refreshed while streaming: %+v", out)
	}
	if next := onlyFetch(t, rt.EndStream()); next.Tool != "list" {
		t.Fatalf("unexpected tool: %s", next.Tool)
	}
}

func TestSharedQueryAfterEdit(t *testing.T) {
	p := testPage{t, NewRuntime(fixtureLibrary(t))}
	src := `root = Stack([label])
label = Text(a.name + ":" + b.name)
a = Query("same", {}, {name:"a"})
b = Query("same", {}, {name:"b"})`
	f := onlyFetch(t, p.rt.SetProgram(Parse(src, p.rt.lib), false))
	edited := strings.Replace(src, `"same"`, `"other"`, 1)
	g := onlyFetch(t, p.rt.SetProgram(Parse(edited, p.rt.lib), false))
	p.rt.Deliver(f.ID, jsonValue(t, `{"name":"first"}`), nil, t0)
	if got := p.show("label"); got != `"a:first"` {
		t.Fatalf("shared answer went to the wrong query: %s", got)
	}
	p.rt.Deliver(g.ID, jsonValue(t, `{"name":"second"}`), nil, t0)
	if got := p.show("label"); got != `"second:first"` {
		t.Errorf("after both deliveries: %s", got)
	}
}

func TestQueryStatusSharedDependencies(t *testing.T) {
	lib := fixtureLibrary(t)
	var src strings.Builder
	src.WriteString("root = Stack([])\nq0 = Query(\"start\", {}, null)\nq1 = Query(\"one\", {a:q0}, null)\n")
	for i := 2; i <= 32; i++ {
		fmt.Fprintf(&src, "q%d = Query(\"t%d\", {a:q%d, b:q%d}, null)\n", i, i, i-1, i-2)
	}
	rt := NewRuntime(lib)
	f := onlyFetch(t, rt.SetProgram(Parse(src.String(), lib), false))
	if loading, _ := rt.QueryStatus("q32"); !loading {
		t.Fatal("pending ancestor not reported")
	}
	rt.Deliver(f.ID, nil, errors.New("offline"), t0)
	if loading, _ := rt.QueryStatus("q32"); loading {
		t.Fatal("failed ancestor still reported as pending")
	}
}

func TestQueryCycleNeverRuns(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	src := `root = Stack([Metric("N", @Count(a.rows)), Metric("M", @Count(c.rows))])
a = Query("x", {v: b.v}, {rows: []})
b = Query("y", {v: a.v}, {rows: []})
c = Query("z", {v: a.v}, {rows: []})
s = Query("self", {v: s.v}, {rows: []})
`
	if f := fetches(rt.SetProgram(Parse(src, lib), false)); len(f) > 0 {
		t.Errorf("fetched %+v", f)
	}
	if f := fetches(rt.Refresh()); len(f) > 0 {
		t.Errorf("refresh fetched %+v", f)
	}
	codes := map[string]int{}
	for _, p := range rt.Problems() {
		codes[p.Code]++
	}
	if codes["query-cycle"] != 2 {
		t.Errorf("problems = %+v, want two query-cycle", rt.Problems())
	}
}

func TestRefreshInterval(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	src := "root = Stack([Metric(\"N\", @Count(t.rows))])\nt = Query(\"list\", {}, {rows: []}, 30)\n"
	f := onlyFetch(t, rt.SetProgram(Parse(src, lib), false))
	out := rt.Deliver(f.ID, jsonValue(t, `{"rows": []}`), nil, t0)
	want := WakeEffect{At: t0.Add(30 * time.Second)}
	if !hasEffect(out, want) {
		t.Fatalf("deliver = %+v, want %+v", out, want)
	}
	if f := fetches(rt.Tick(t0.Add(29 * time.Second))); len(f) > 0 {
		t.Errorf("early tick fetched %+v", f)
	}
	f = onlyFetch(t, rt.Tick(t0.Add(30*time.Second)))
	out = rt.Deliver(f.ID, jsonValue(t, `{"rows": [1]}`), nil, t0.Add(31*time.Second))
	if !hasEffect(out, WakeEffect{At: t0.Add(61 * time.Second)}) {
		t.Errorf("next wake missing: %+v", out)
	}
	// Removing the interval stops the refresh.
	rt.SetProgram(Parse("root = Stack([Metric(\"N\", @Count(t.rows))])\nt = Query(\"list\", {}, {rows: []})\n", lib), false)
	if f := fetches(rt.Tick(t0.Add(time.Hour))); len(f) > 0 {
		t.Errorf("tick fetched %+v after the interval went", f)
	}
}

func TestRefreshQueueAfterEdit(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	src := "root = Stack([])\na = Query(\"a\", {}, null, 20)\nb = Query(\"b\", {}, null, 10)\nc = Query(\"c\", {}, null, 30)"
	for _, f := range fetches(rt.SetProgram(Parse(src, lib), false)) {
		rt.Deliver(f.ID, nil, nil, t0)
	}
	// Remove the earliest query and move another ahead of the rest.
	src = strings.Replace(src, "b = Query(\"b\", {}, null, 10)\n", "", 1)
	src = strings.Replace(src, "null, 30", "null, 5", 1)
	out := rt.SetProgram(Parse(src, lib), false)
	if !hasEffect(out, WakeEffect{At: t0.Add(5 * time.Second)}) {
		t.Fatalf("missing updated wake: %+v", out)
	}
	out = rt.Tick(t0.Add(5 * time.Second))
	if f := onlyFetch(t, out); f.Tool != "c" || !hasEffect(out, WakeEffect{At: t0.Add(20 * time.Second)}) {
		t.Fatalf("wrong refresh order: %+v", out)
	}
}

func hasEffect(effects []Effect, want Effect) bool {
	for _, e := range effects {
		if e == want {
			return true
		}
	}
	return false
}

func TestFormStatePerEvent(t *testing.T) {
	p := mount(t, `$x = 1
root = Stack([b])
b = Button("Go", Action([@ToAssistant("a"), @Set($x, 2), @ToAssistant("b", {n: $x})]))
`)
	evs := events(p.click("b", ""))
	want := []string{
		`{"type":"continue_conversation","humanFriendlyMessage":"a","params":{},"formState":{"$x":1}}`,
		`{"type":"continue_conversation","humanFriendlyMessage":"b","params":{"context":{"n":1}},"formState":{"$x":2}}`,
	}
	if len(evs) != len(want) {
		t.Fatalf("events = %+v", evs)
	}
	for i := range want {
		if got := eventJSON(t, evs[i]); got != want[i] {
			t.Errorf("event %d = %s\nwant %s", i, got, want[i])
		}
	}
}

// An event inside a form carries the form's fields; before any field of it
// is set, the form has no store entry and the event carries the whole
// store, as lang-core's getFormPayload does.
func TestFormStateBeforeAnyField(t *testing.T) {
	p := mount(t, `$x = 1
root = Stack([Form("f", [n, b])])
n = Input("n", "N")
b = Button("Go", @ToAssistant("a"))
`)
	want := `{"type":"continue_conversation","humanFriendlyMessage":"a","params":{},"formName":"f","formState":{"$x":1}}`
	if evs := events(p.click("b", "f")); len(evs) != 1 || eventJSON(t, evs[0]) != want {
		t.Errorf("events = %+v, want %s", evs, want)
	}
	p.rt.SetField("f", "input", "n", String("v"))
	want = `{"type":"continue_conversation","humanFriendlyMessage":"a","params":{},"formName":"f","formState":{"f":{"n":{"value":"v","componentType":"input"}}}}`
	if evs := events(p.click("b", "f")); len(evs) != 1 || eventJSON(t, evs[0]) != want {
		t.Errorf("events = %+v, want %s", evs, want)
	}
}

// Typing into a field bound to a $name, which writes the $name, clears the
// field's validation error, in a form and at page level.
func TestBoundFieldErrorClearedByTyping(t *testing.T) {
	p := mount(t, `$a = ""
$b = ""
root = Stack([Form("f", [a]), b])
a = Input("a", "A", $a, {required: true})
b = Input("b", "B", $b, {required: true})
`)
	for _, tt := range []struct{ form, field, name string }{{"f", "a", "$a"}, {"", "b", "$b"}} {
		if got := p.rt.Validate(tt.form); len(got) != 1 || got[0] != tt.field {
			t.Fatalf("Validate(%q) = %v, want [%s]", tt.form, got, tt.field)
		}
		p.rt.SetState(tt.name, String("x"))
		if msg := p.rt.FieldError(tt.form, tt.field); msg != "" {
			t.Errorf("after typing into %s, %s keeps its error %q", tt.name, tt.field, msg)
		}
	}
}

func TestUserStateSurvivesReparse(t *testing.T) {
	lib := fixtureLibrary(t)
	p := mount(t, "$q = \"a\"\n$r = \"a\"\nroot = Stack([Text($q), Text($r)])\n")
	p.rt.SetState("$q", String("typed"))
	p.rt.SetProgram(Parse("$q = \"b\"\n$r = \"b\"\nroot = Stack([Text($q), Text($r)])\n", lib), false)
	if q, r := p.state("$q"), p.state("$r"); q != String("typed") || r != String("b") {
		t.Errorf("$q = %v, $r = %v; want the user's value and the new default", q, r)
	}
	// Writing the same value is still a user change.
	p.rt.SetState("$r", String("b"))
	p.rt.SetProgram(Parse("$q = \"c\"\n$r = \"c\"\nroot = Stack([Text($q), Text($r)])\n", lib), false)
	if r := p.state("$r"); r != String("b") {
		t.Errorf("$r = %v, want b", r)
	}
	// A declaration gone while streaming keeps its key.
	p.rt.SetProgram(Parse("root = Stack([Text(\"x\")])\n", lib), true)
	if _, ok := p.rt.State().Get("$q"); !ok {
		t.Error("$q was deleted")
	}
}

func TestResetRestoresDefault(t *testing.T) {
	lib := fixtureLibrary(t)
	p := mount(t, "$q = \"a\"\nroot = Stack([b])\nb = Button(\"Clear\", @Reset($q))\n")
	p.rt.SetState("$q", String("typed"))
	p.click("b", "")
	if q := p.state("$q"); q != String("a") {
		t.Errorf("$q = %v, want a", q)
	}
	// Reset makes it a default again, which a later parse may replace.
	p.rt.SetProgram(Parse("$q = \"z\"\nroot = Stack([b])\nb = Button(\"Clear\", @Reset($q))\n", lib), false)
	if q := p.state("$q"); q != String("z") {
		t.Errorf("$q = %v, want z", q)
	}
}

const formPage = `$email = ""
root = Stack([Form("signup", [email, name, send, other]), outside])
email = Input("email", "Email", $email, {required: true, email: true})
name = Input("name", "Name", null, {required: true, minLength: 2})
send = Button("Send", @ToAssistant("Sign up"))
other = Button("Prefill", @Set($email, "a@b.co"))
outside = Button("Help")
`

func TestFormValidationBlocksSubmit(t *testing.T) {
	p := mount(t, formPage)
	if evs := events(p.click("send", "signup")); len(evs) != 0 {
		t.Fatalf("submitted an invalid form: %+v", evs)
	}
	if p.rt.FieldError("signup", "email") == "" || p.rt.FieldError("signup", "name") == "" {
		t.Errorf("errors: email %q, name %q", p.rt.FieldError("signup", "email"), p.rt.FieldError("signup", "name"))
	}
	// An action that sends nothing does not validate.
	p.click("other", "signup")
	if p.state("$email") != String("a@b.co") {
		t.Error("@Set in the form did not run")
	}
	if p.rt.FieldError("signup", "email") == "" {
		t.Error("@Set cleared the error; only the user's typing does")
	}
	p.rt.SetState("$email", String("a@b.co"))
	if p.rt.FieldError("signup", "email") != "" {
		t.Error("typing into the bound $email kept its error")
	}
	p.rt.SetField("signup", "input", "name", String("x"))
	if p.rt.FieldError("signup", "name") != "" {
		t.Error("typing kept the error")
	}
	if evs := events(p.click("send", "signup")); len(evs) != 0 {
		t.Fatal("submitted with a short name")
	}
	if p.rt.FieldError("signup", "name") == "" || p.rt.FieldError("signup", "email") != "" {
		t.Errorf("errors: email %q, name %q", p.rt.FieldError("signup", "email"), p.rt.FieldError("signup", "name"))
	}
	p.rt.SetField("signup", "input", "name", String("Ann"))
	evs := events(p.click("send", "signup"))
	want := `{"type":"continue_conversation","humanFriendlyMessage":"Sign up","params":{},"formName":"signup","formState":{"signup":{"name":{"value":"Ann","componentType":"input"}}}}`
	if len(evs) != 1 || eventJSON(t, evs[0]) != want {
		t.Errorf("events = %+v, want %s", evs, want)
	}
	// A control outside the form is not held back by it.
	p.rt.SetField("signup", "input", "name", String(""))
	if evs := events(p.click("outside", "")); len(evs) != 1 || evs[0].HumanFriendlyMessage != "Help" {
		t.Errorf("default action = %+v", evs)
	}
}

// Validate checks one form's fields, or the page-level ones, in tree
// order; Act never validates.
func TestValidate(t *testing.T) {
	p := mount(t, `root = Stack([Form("f", [a, b, go]), c])
a = Input("a", "A", null, {required: true})
b = Input("b", "B", null, {minLength: 2})
c = Input("c", "C", null, {required: true})
go = Button("Go", @ToAssistant("x"))
`)
	p.rt.SetField("f", "input", "b", String("x"))
	if got := p.rt.Validate("f"); fmt.Sprint(got) != "[a b]" {
		t.Errorf(`Validate("f") = %v, want [a b]`, got)
	}
	if p.rt.FieldError("f", "a") == "" || p.rt.FieldError("f", "b") == "" || p.rt.FieldError("", "c") != "" {
		t.Errorf("errors: a %q, b %q, c %q", p.rt.FieldError("f", "a"), p.rt.FieldError("f", "b"), p.rt.FieldError("", "c"))
	}
	plan, _ := p.element("go").Prop("action").(*Plan)
	if evs := events(p.rt.Act("Go", "f", plan)); len(evs) != 1 {
		t.Errorf("Act on an invalid form sent %+v, want the event", evs)
	}
	if got := p.rt.Validate(""); fmt.Sprint(got) != "[c]" {
		t.Errorf(`Validate("") = %v, want [c]`, got)
	}
	p.rt.SetField("f", "input", "a", String("y"))
	p.rt.SetField("f", "input", "b", String("yz"))
	if got := p.rt.Validate("f"); got != nil {
		t.Errorf(`Validate("f") = %v, want nil`, got)
	}
	if p.rt.FieldError("f", "a") != "" {
		t.Errorf("a kept its error %q", p.rt.FieldError("f", "a"))
	}
}

// == and != compare objects by identity, as JavaScript does: every read
// of a $name, a query or a mutation is the one stored object, and every
// evaluation of a literal or a value statement a new one.
func TestReferenceIdentity(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"state object", "$o = {x: 1}\nt = Text($o == $o ? \"same\" : \"diff\")", "same"},
		{"state object !=", "$o = {x: 1}\nt = Text($o != $o ? \"ne\" : \"eq\")", "eq"},
		{"state list", "$l = [1]\nt = Text($l == $l ? \"same\" : \"diff\")", "same"},
		{"state field", "$o = {l: [1]}\nt = Text($o.l == $o.l ? \"same\" : \"diff\")", "same"},
		{"equal literal", "$l = [1]\nt = Text($l == [1] ? \"same\" : \"diff\")", "diff"},
		// An empty list has no identity here; lang-core says "same".
		{"empty state list", "$l = []\nt = Text($l == $l ? \"same\" : \"diff\")", "diff"},
		{"value statement", "a = {x: 1}\nt = Text(a == a ? \"same\" : \"diff\")", "diff"},
		{"component statement", "c = Text(\"x\")\nt = Text(c == c ? \"same\" : \"diff\")", "diff"},
		{"query defaults", "q = Query(\"t\", {}, {x: 1})\nt = Text(q == q ? \"same\" : \"diff\")", "same"},
		{"mutation", "m = Mutation(\"t\", {})\nt = Text(m == m ? \"same\" : \"diff\")", "same"},
		{"two mutations", "m = Mutation(\"t\", {})\nn = Mutation(\"t\", {})\nt = Text(m == n ? \"same\" : \"diff\")", "diff"},
		{"filter", "$l = [{x: 1}, {x: 2}]\nt = Text(@Count(@Filter($l, \"\", \"==\", $l[1])) == 1 ? \"same\" : \"diff\")", "same"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := mount(t, "root = Stack([t])\n"+tt.src)
			if got := p.show("t"); got != `"`+tt.want+`"` && got != tt.want {
				t.Errorf("t shows %s, want %s", got, tt.want)
			}
		})
	}
}

// A $name @Set to another's value holds the same object. As in lang-core's
// store, writing an object whose keys hold the same values keeps the
// stored one; any other value replaces it.
func TestSetKeepsIdentity(t *testing.T) {
	p := mount(t, `$a = {x: 1}
$b = null
root = Stack([t, copy, alike, other])
t = Text($a == $b ? "same" : "diff")
copy = Button("Copy", @Set($b, $a))
alike = Button("Alike", @Set($b, {x: 1}))
other = Button("Other", @Set($b, {x: 2}))
`)
	steps := []struct{ click, want string }{
		{"copy", `"same"`},
		{"alike", `"same"`},
		{"other", `"diff"`},
		{"alike", `"diff"`},
	}
	if got := p.show("t"); got != `"diff"` {
		t.Fatalf("before: t shows %s", got)
	}
	for _, s := range steps {
		p.click(s.click, "")
		if got := p.show("t"); got != s.want {
			t.Errorf("after %s: t shows %s, want %s", s.click, got, s.want)
		}
	}
}

// A query's defaults may read the defaults of a query declared after it
// (spec §2.3); defaults that read each other end, the read closing the
// loop as null.
func TestQueryDefaultsHoisted(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"later", "a = Query(\"t\", {}, {x: c.y})\nc = Query(\"u\", {}, {y: \"Y\"})", `"Y"`},
		{"earlier", "c = Query(\"u\", {}, {y: \"Y\"})\na = Query(\"t\", {}, {x: c.y})", `"Y"`},
		{"chain", "a = Query(\"t\", {}, {x: b.x})\nb = Query(\"t\", {}, {x: c.y})\nc = Query(\"u\", {}, {y: \"Y\"})", `"Y"`},
		{"loop", "a = Query(\"t\", {}, {x: c.y})\nc = Query(\"u\", {}, {y: a.x})", "null"},
		{"self", "a = Query(\"t\", {}, {x: a.x})", "null"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := "root = Stack([t])\nt = Text(a.x)\n" + tt.src
			if got := mount(t, src).show("t"); got != tt.want {
				t.Errorf("t shows %s, want %s", got, tt.want)
			}
			lib := fixtureLibrary(t)
			sum, _ := fixtureSummary(Parse(src, lib), lib)
			text := sum["root"].(map[string]any)["props"].(map[string]any)["children"].([]any)[0].(map[string]any)["props"].(map[string]any)["text"]
			v, _ := FromGo(text)
			if got := string(MarshalJSON(v)); got != tt.want {
				t.Errorf("fixture summary shows %s, want %s", got, tt.want)
			}
		})
	}
}

// Actions summarizes a plan as the fixtures do, Set values with the state
// as it is now.
func TestActions(t *testing.T) {
	p := mount(t, `$n = 1
root = Stack([b])
m = Mutation("t", {})
b = Button("Go", Action([@ToAssistant("hi"), @ToAssistant("ctx", {k: 1}), @OpenUrl("https://x.y"), @Set($n, $n + 1), @Reset($n), @Run(m), @CopyToClipboard("c")]))
`)
	plan, _ := p.element("b").Prop("action").(*Plan)
	p.rt.SetState("$n", Number(5))
	var got []string
	for _, a := range p.rt.Actions(plan) {
		got = append(got, a.Name+string(MarshalJSON(a.Args)))
	}
	want := `[ToAssistant["hi"] ToAssistant["ctx",{"k":1}] OpenUrl["https://x.y"] Set["$n",6] Reset["$n"] Run["m"] CopyToClipboard["c"]]`
	if fmt.Sprint(got) != want {
		t.Errorf("Actions = %v\nwant      %s", got, want)
	}
	if p.rt.Actions(nil) != nil {
		t.Error("a default action has actions")
	}
}

func TestSnapshotRestore(t *testing.T) {
	lib := fixtureLibrary(t)
	rt := NewRuntime(lib)
	open := onlyFetch(t, rt.SetProgram(Parse(filterPage, lib), false))
	rt.SetField("", "input", "note", String("hi"))
	closed := onlyFetch(t, rt.SetState("$status", String("closed")))
	rt.Deliver(open.ID, jsonValue(t, `{"rows": [1]}`), nil, t0)
	rt.Deliver(closed.ID, jsonValue(t, `{"rows": [1, 2]}`), nil, t0)
	state, reads := rt.Snapshot()
	if got := string(MarshalJSON(state)); got != `{"$status":"closed","note":{"value":"hi","componentType":"input"}}` {
		t.Errorf("state = %s", got)
	}

	again := NewRuntime(lib)
	again.Restore(state, reads)
	f2 := onlyFetch(t, again.SetProgram(Parse(filterPage, lib), false))
	if string(MarshalJSON(f2.Args)) != `{"status":"closed"}` {
		t.Errorf("restored fetch = %+v", f2)
	}
	// The saved read shows until the fetch answers.
	if got := rows(again); got != 2 {
		t.Errorf("rows = %d, want the saved 2", got)
	}
}

func TestEventJSON(t *testing.T) {
	params := NewMap(1)
	params.Set("url", String("https://openui.com"))
	e := Event{Type: "open_url", Params: params, FormState: NewMap(0)}
	if got, want := eventJSON(t, e), `{"type":"open_url","humanFriendlyMessage":"","params":{"url":"https://openui.com"},"formState":{}}`; got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

// An answer works out again only the queries reading the query answered,
// not every query: a chain of n queries, each waiting for the one before,
// costs a constant number of steps per answer.
func TestAnswerReappliesOnlyReaders(t *testing.T) {
	const n = 200
	lib := fixtureLibrary(t)
	var b strings.Builder
	b.WriteString("root = Stack([Text(\"x\")])\nq0 = Query(\"t0\", {}, null)\n")
	for k := 1; k < n; k++ {
		fmt.Fprintf(&b, "q%d = Query(\"t%d\", {x: q%d.v}, null)\n", k, k, k-1)
	}
	rt := NewRuntime(lib)
	queue := fetches(rt.SetProgram(Parse(b.String(), lib), false))
	answered, steps := 0, 0
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if want := fmt.Sprintf("q%d", answered); f.Statement != want {
			t.Fatalf("fetch for %s, want %s", f.Statement, want)
		}
		result := NewMap(1)
		result.Set("v", Number(answered))
		answered++
		queue = append(queue, fetches(rt.Deliver(f.ID, result, nil, t0))...)
		steps += rt.budget.steps
	}
	if answered != n {
		t.Fatalf("answered %d fetches, want %d", answered, n)
	}
	if steps > 20*n {
		t.Errorf("answering %d chained queries took %d steps, want them linear in n", n, steps)
	}
}

func BenchmarkAnswerQueryChain(b *testing.B) {
	benchmarkQueries(b, false)
}

func BenchmarkQueryFanOut(b *testing.B) {
	benchmarkQueries(b, true)
}

func benchmarkQueries(b *testing.B, fanOut bool) {
	lib := loadFixtureLibrary(b)
	for _, n := range []int{40, 400, 1600} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var src strings.Builder
			src.WriteString("root = Stack([])\nq0 = Query(\"t\", {}, {v: 0})\n")
			for k := 1; k < n; k++ {
				parent := k - 1
				if fanOut {
					parent = 0
				}
				// Each pair of siblings shares a key.
				fmt.Fprintf(&src, "q%d = Query(\"t%d\", {x: q%d.v}, {v: 0})\n", k, (k+1)/2, parent)
			}
			p := Parse(src.String(), lib)
			b.ReportAllocs()
			for b.Loop() {
				rt := NewRuntime(lib)
				queue := rt.SetProgram(p, false)
				for i := 0; i < len(queue); i++ {
					if f, ok := queue[i].(FetchEffect); ok {
						result := NewMap(1)
						result.Set("v", Number(f.ID))
						queue = append(queue, rt.Deliver(f.ID, result, nil, t0)...)
					}
				}
			}
		})
	}
}

func BenchmarkRuntimeTree(b *testing.B) {
	lib := loadFixtureLibrary(b)
	for _, tt := range []struct{ name, arg string }{{"static", `"static"`}, {"dynamic", `$label`}} {
		b.Run(tt.name, func(b *testing.B) {
			src := "$label = \"dynamic\"\nroot = Stack([" + strings.Repeat("Text("+tt.arg+"),", 500) + "])"
			rt := NewRuntime(lib)
			rt.SetProgram(Parse(src, lib), false)
			if root, problems := rt.Tree(); root == nil || len(problems) != 0 || len(root.Prop("children").(List)) != 500 {
				b.Fatalf("invalid benchmark tree: %+v", problems)
			}
			b.ReportAllocs()
			for b.Loop() {
				rt.Tree()
			}
		})
	}
}

// What the runtime hands out is the host's to modify: it shares nothing
// with the Program, the store, another call's result or another Runtime.
func TestHandedOutValuesAreCopies(t *testing.T) {
	lib := fixtureLibrary(t)
	p := Parse(`root = Stack([t, b])
t = Text("a=" + $o.a)
b = Button("Go", @ToAssistant("hi", {o: $o}))
q = Query("list", {o: $o}, {rows: []})
$o = {a: 1}`, lib)
	rt := NewRuntime(lib)
	set := func(v Value) {
		t.Helper()
		m, ok := v.(*Map)
		if !ok {
			t.Fatalf("%s is no object", MarshalJSON(v))
		}
		m.Set("a", Number(99))
		m.Delete("rows")
	}
	get := func(v Value, key string) Value {
		v, _ = v.(*Map).Get(key)
		return v
	}

	set(get(onlyFetch(t, rt.SetProgram(p, false)).Args, "o"))
	set(get(rt.State(), "$o"))
	tree, _ := rt.Tree()
	tree.Props.Set("children", List{})
	pg := testPage{t, rt}
	ev := events(pg.click("b", ""))[0]
	set(get(get(ev.Params, "context"), "o"))
	set(get(ev.FormState, "$o"))

	if got := pg.show("t"); got != `"a=1"` {
		t.Errorf("tree shows %s, want \"a=1\"", got)
	}
	if v, _ := p.State.Get("$o"); !Equal(v, jsonValue(t, `{"a": 1}`)) {
		t.Errorf("the Program's $o = %s", MarshalJSON(v))
	}
	again := events(pg.click("b", ""))[0]
	if got := string(MarshalJSON(again.Params)); got != `{"context":{"o":{"a":1}}}` {
		t.Errorf("second event's params = %s", got)
	}

	// A root with nothing left to work out is still not the Program's.
	static := Parse(`root = Stack([Text("x")])`, lib)
	first := NewRuntime(lib)
	first.SetProgram(static, false)
	mine, _ := first.Tree()
	if mine == static.Root {
		t.Fatal("Tree returned the Program's root")
	}
	mine.Props.Set("children", List{})
	second := NewRuntime(lib)
	second.SetProgram(static, false)
	theirs, _ := second.Tree()
	if got := string(MarshalJSON(theirs)); !strings.Contains(got, `"x"`) {
		t.Errorf("another Runtime's tree = %s", got)
	}
}
