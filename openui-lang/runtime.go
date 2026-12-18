package openuilang

import (
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// The running page (spec §5, §6): the state store, form fields and their
// validation, actions, queries and mutations. It follows lang-core's
// runtime/store.ts, runtime/queryManager.ts and runtime/renderer, minus
// the UI and the I/O: every call returns the Effects the host carries out,
// and the host answers each fetch with Runtime.Deliver.

// ErrToolNotFound reports a fetch for a tool the host does not have (spec
// §6.4). A host answers such a fetch with it, or with a [ToolNotFoundError]
// listing the tools it has, which matches it under [errors.Is].
var ErrToolNotFound = errors.New("openuilang: tool not found")

// ToolNotFoundError is a fetch for a tool the host does not have (spec
// §6.4), with the tools it does have: they become the problem's hint, so the
// model can pick one.
type ToolNotFoundError struct {
	Tools []string
}

func (e ToolNotFoundError) Error() string {
	if len(e.Tools) == 0 {
		return "openuilang: tool not found; no tools available"
	}
	return "openuilang: tool not found; available: " + strings.Join(e.Tools, ", ")
}

// Is makes a ToolNotFoundError match [ErrToolNotFound].
func (e ToolNotFoundError) Is(target error) bool { return target == ErrToolNotFound }

// notFound reports a tool-not-found error and the tools it lists.
func notFound(err error) ([]string, bool) {
	if !errors.Is(err, ErrToolNotFound) {
		return nil, false
	}
	var v ToolNotFoundError
	if errors.As(err, &v) {
		return v.Tools, true
	}
	var p *ToolNotFoundError
	if errors.As(err, &p) && p != nil {
		return p.Tools, true
	}
	return nil, true
}

// Effect is what the host does next: a [FetchEffect], [WakeEffect],
// [EventEffect] or [RedrawEffect].
//
//sumtype:decl
type Effect interface{ isEffect() }

// FetchEffect asks the host to call Tool with Args, then to hand the answer
// to [Runtime.Deliver] with ID. Statement is the Query or Mutation statement
// that asked (spec §6.1, §6.2). Calls run concurrently; answers may come in
// any order. Args is the host's: it shares nothing with the runtime.
type FetchEffect struct {
	ID        uint64
	Statement string
	Tool      string
	Args      Value
	// Mutation reports a Mutation run by @Run. The rest of its action waits
	// for the answer (spec §6.3).
	Mutation bool
}

// WakeEffect asks the host to call [Runtime.Tick] at At, when a query's
// refresh interval is due (spec §6.1). A later WakeEffect replaces an
// earlier one.
type WakeEffect struct{ At time.Time }

// EventEffect hands an action event to the host (spec §6.3).
type EventEffect struct{ Event }

// RedrawEffect reports that what the page shows changed: draw [Runtime.Tree]
// again.
type RedrawEffect struct{}

func (FetchEffect) isEffect()  {}
func (WakeEffect) isEffect()   {}
func (EventEffect) isEffect()  {}
func (RedrawEffect) isEffect() {}

// Event is an action event for the host (spec §6.3; prompt.md §6.3):
// "continue_conversation" from @ToAssistant or a default action, "open_url"
// from @OpenUrl, or a library action's name. Its Params and FormState are
// the host's: they share nothing with the runtime or with another event.
type Event struct {
	Type string
	// HumanFriendlyMessage is @ToAssistant's message or a default action's
	// label, and empty for the other events.
	HumanFriendlyMessage string
	// Params holds @ToAssistant's context, @OpenUrl's url, or a library
	// action's arguments by param name.
	Params *Map
	// FormName is the form around the control, or "" outside any form.
	FormName string
	// FormState is the form's fields as {form: {field: {value,
	// componentType}}}, or outside a form the whole state store, as of when
	// the action ran.
	FormState Value
}

// MarshalJSON writes the event in the wire shape of spec §6.3, leaving
// formName out outside a form.
func (e Event) MarshalJSON() ([]byte, error) {
	b := append(make([]byte, 0, 128), `{"type":`...)
	b = appendJSONString(b, e.Type)
	b = append(b, `,"humanFriendlyMessage":`...)
	b = appendJSONString(b, e.HumanFriendlyMessage)
	b = append(b, `,"params":`...)
	if e.Params == nil {
		b = append(b, "{}"...)
	} else {
		b = appendJSON(b, e.Params)
	}
	if e.FormName != "" {
		b = append(b, `,"formName":`...)
		b = appendJSONString(b, e.FormName)
	}
	b = append(b, `,"formState":`...)
	b = appendJSON(b, e.FormState)
	return append(b, '}'), nil
}

// Function implements one of the library's own functions (spec §3.6). It
// gets the args checked against the function's params schema, by param
// name.
type Function func(args *Map) (Value, error)

// SavedRead is a query result kept with a stored page (prompt.md §7): until
// the query's own fetch answers, a restored page shows it instead of the
// query's defaults, as long as the query asks the same tool with the same
// args.
type SavedRead struct {
	Tool  string
	Args  Value
	Value Value
	// At is when the result came.
	At time.Time
}

// Runtime runs one rendered program: it holds the state store (spec §5),
// runs actions (spec §6.3) and the query and mutation lifecycles (spec
// §6.1, §6.2), and works out the tree to draw. It is synchronous and does
// no I/O: each call returns the [Effect]s for the host to carry out.
//
// Values handed in (to SetState, SetField, Deliver, Restore, or returned by
// a [Function]) are kept as they are and must not be modified afterwards.
// Values handed out (by Tree, State, Field, Snapshot, Actions, and in
// effects) are copies the caller may modify.
//
// Each call evaluates within its own budget of steps (see the package's
// limits); evaluation cut off for running out of it is reported by
// [Runtime.Problems] until the next [Runtime.SetProgram].
//
// Make one with [NewRuntime]: the zero Runtime is not usable. A Runtime is
// not safe for concurrent use.
type Runtime struct {
	// Functions implements the library's own functions by name. A function
	// without one evaluates to null, as in lang-core.
	Functions map[string]Function

	lib       *Library
	prog      *Program
	streaming bool
	store     store
	// queries are the registered queries in declaration order, and
	// queryIDs the same by statement name.
	queries  []*queryEntry
	queryIDs map[string]*queryEntry
	// cache holds fetched results by query key (tool, args and the $names
	// the args read), shared by the queries asking the same.
	cache       map[string]*cacheEntry
	mutations   []*mutationEntry
	mutationIDs map[string]*mutationEntry
	fetches     map[uint64]*fetch
	// budget is what the current call may still evaluate; overrun reports
	// that a call since the last SetProgram ran out.
	budget  *budget
	overrun bool
	lastID  uint64
	saved   map[string]SavedRead
	errors  []fieldError
	// defaults holds the queries' defaults of the program last synced,
	// worked out on first read since the last round of syncQueries;
	// readers holds by query name the indices of its queries reading the
	// query's result.
	defaults queryDefaults
	readers  map[string][]int
	synced   *Program
	// now is the latest time the host gave; wakeAt the wake time last
	// asked for.
	now, wakeAt time.Time
}

// NewRuntime returns a runtime for programs parsed against lib. A nil lib
// knows only the built-ins.
func NewRuntime(lib *Library) *Runtime {
	if lib == nil {
		lib = builtinLibrary()
	}
	return &Runtime{
		lib:         lib,
		prog:        emptyProgram(false),
		store:       store{values: NewMap(0), pristine: make(map[string]bool)},
		queryIDs:    make(map[string]*queryEntry),
		cache:       make(map[string]*cacheEntry),
		mutationIDs: make(map[string]*mutationEntry),
		fetches:     make(map[uint64]*fetch),
		budget:      newBudget(),
	}
}

// store is the state store (spec §5.1): $names and form fields, flat. A
// value still at its declared default may be replaced by a later parse;
// one the user or an action wrote never is.
type store struct {
	values *Map
	// pristine holds the keys still at their declared default.
	pristine map[string]bool
}

func (s *store) get(name string) Value {
	v, _ := s.values.Get(name)
	return v
}

// set writes name, reporting whether its value changed. As in lang-core's
// store, a write of the value stored, or of an object whose keys hold the
// same values, keeps the stored one (sameObject sees no change).
func (s *store) set(name string, v Value, pristine bool) bool {
	if pristine {
		s.pristine[name] = true
	} else {
		delete(s.pristine, name)
	}
	if cur, ok := s.values.Get(name); ok && (sameValue(cur, v) || shallowEqual(cur, v)) {
		return false
	}
	s.values.Set(name, v)
	return true
}

// shallowEqual reports two objects with the same keys holding the same
// values (sameValue).
func shallowEqual(a, b Value) bool {
	x, ok := a.(*Map)
	y, ok2 := b.(*Map)
	if !ok || !ok2 || x.Len() != y.Len() {
		return false
	}
	for k, v := range x.All() {
		if w, ok := y.Get(k); !ok || !sameValue(v, w) {
			return false
		}
	}
	return true
}

// initialize applies a parse's declared defaults (spec §5.1): they fill
// keys that are unset or still pristine. Keys are never deleted, since a
// declaration may vanish for a moment while streaming.
func (s *store) initialize(defaults *Map) bool {
	changed := false
	for k, v := range defaults.All() {
		cur, ok := s.values.Get(k)
		switch {
		case !ok:
			s.pristine[k] = true
		case !s.pristine[k] || Equal(cur, v):
			continue
		}
		s.values.Set(k, v)
		changed = true
	}
	return changed
}

// unwrapField reads a form field's {value, componentType} as its value;
// expressions read fields this way.
func unwrapField(v Value) Value {
	if m, ok := v.(*Map); ok {
		if x, ok := m.Get("value"); ok {
			return x
		}
	}
	return v
}

// queryEntry is a registered query: what it asked last and how it stands.
type queryEntry struct {
	id   string
	tool string
	args Value
	// key is the cache key of the current call; prevKey the one whose result
	// stays visible while it loads (spec §6.1).
	key, prevKey string
	// waitFor are the queries it reads; waiting reports one without a result
	// yet.
	waitFor      []string
	waiting      bool
	everFetched  bool
	needsRefetch bool
	refresh      time.Duration
	next         time.Time
	problem      *Problem
}

// cacheEntry is the result for one query key.
type cacheEntry struct {
	data Value
	// has reports a result: null is one.
	has bool
	// failed reports that the last fetch failed: it is not fetched again
	// until a refresh.
	failed   bool
	inFlight uint64
	at       time.Time
}

// mutationEntry is a registered mutation (spec §6.2).
type mutationEntry struct {
	id, tool string
	// status is idle, loading, success or error.
	status string
	// result is what a reference reads, {status, data, error}: one object
	// until the status changes, as lang-core keeps it.
	result  *Map
	running uint64
	problem *Problem
}

// settle sets the mutation's status and result.
func (m *mutationEntry) settle(status string, data, err Value) {
	m.status = status
	m.result = mutationResult(status, data, err)
}

func mutationResult(status string, data, err Value) *Map {
	out := NewMap(3)
	out.Set("status", String(status))
	out.Set("data", data)
	out.Set("error", err)
	return out
}

// fetch is a call handed to the host and not answered yet.
type fetch struct {
	statement, key, tool string
	mutation             bool
	// rest is what is left of the action that ran the mutation, run when it
	// succeeds, in form.
	rest []step
	form string
}

// fieldError is a form field that failed its validation rules (spec §5.4).
type fieldError struct {
	form, name string
	// binding is the $name the field is bound to: writing it clears the
	// error.
	binding string
	message string
}

// effects collects what one call returns. Redraw goes last, once.
type effects struct {
	out    []Effect
	redraw bool
	// stateChanged reports a state write the queries have not seen yet.
	stateChanged bool
}

func (fx *effects) add(e Effect) { fx.out = append(fx.out, e) }

// finish brings the queries up to date with the state, asks for a wake when
// the next refresh moved, and returns the effects.
func (r *Runtime) finish(fx *effects) []Effect {
	r.flush(fx)
	r.wake(fx, false)
	if fx.redraw {
		fx.add(RedrawEffect{})
	}
	return fx.out
}

// flush runs the queries again after state writes (spec §6.1: a query
// runs again when a $name its args read changes).
func (r *Runtime) flush(fx *effects) {
	if fx.stateChanged {
		fx.stateChanged = false
		r.syncQueries(fx, nil)
	}
}

// SetProgram hands the runtime a parse of the program, while streaming or
// after an edit. Declared state defaults fill what is unset (spec §5.1).
// While streaming, queries and mutations keep what they have (spec §4);
// otherwise queries whose tool or args changed run (spec §6.1).
func (r *Runtime) SetProgram(p *Program, streaming bool) []Effect {
	if p == nil {
		p = emptyProgram(false)
	}
	r.budget, r.overrun = newBudget(), false
	r.prog = p
	r.streaming = streaming
	r.store.initialize(p.State)
	fx := effects{redraw: true}
	r.syncMutations()
	r.syncQueries(&fx, nil)
	return r.finish(&fx)
}

// EndStream reports that the stream ended: queries run now, never before
// (spec §4.6, §6.1).
func (r *Runtime) EndStream() []Effect {
	r.budget = newBudget()
	r.streaming = false
	fx := effects{redraw: true}
	r.syncMutations()
	r.syncQueries(&fx, nil)
	return r.finish(&fx)
}

// Deliver hands the runtime the answer to [FetchEffect] id: the result, or
// the error the tool failed with ([ErrToolNotFound] for a missing tool).
// now is when it came. An answer for args that have changed since is
// dropped (spec §6.1). A mutation's answer resumes or stops the action that
// ran it (spec §6.3).
func (r *Runtime) Deliver(id uint64, result Value, err error, now time.Time) []Effect {
	f := r.fetches[id]
	if f == nil {
		return nil
	}
	delete(r.fetches, id)
	r.budget = newBudget()
	r.now = now
	var fx effects
	if f.mutation {
		r.settleMutation(id, f, result, err, &fx)
	} else if users := r.settleQuery(id, f, result, err, &fx); len(users) > 0 {
		// Queries reading these run now, or again (spec §6.1).
		r.syncQueries(&fx, users)
	}
	return r.finish(&fx)
}

// settleQuery stores a query fetch's answer, returning the queries showing
// it.
func (r *Runtime) settleQuery(id uint64, f *fetch, result Value, err error, fx *effects) []*queryEntry {
	c := r.cache[f.key]
	if c == nil || c.inFlight != id {
		return nil
	}
	c.inFlight = 0
	fx.redraw = true
	var users []*queryEntry
	for _, q := range r.queries {
		if q.key == f.key {
			users = append(users, q)
		}
	}
	if len(users) == 0 {
		// Stale: every query asking this has moved on.
		r.cleanup(f.key)
		return nil
	}
	if err == nil {
		c.data, c.has, c.failed, c.at = result, true, false, r.now
	} else {
		c.failed = true
	}
	for _, q := range users {
		if err != nil {
			q.problem = queryProblem(q.id, f.tool, err)
		} else {
			q.problem = nil
			q.everFetched = true
			if prev := q.prevKey; prev != "" {
				q.prevKey = ""
				r.cleanup(prev)
			}
		}
		if q.refresh > 0 {
			q.next = r.now.Add(q.refresh)
		}
		if q.needsRefetch {
			q.needsRefetch = false
			if c.inFlight == 0 {
				r.startFetch(q, fx)
			}
		}
	}
	return users
}

// queryProblem is a failed query fetch (spec §6.4, §8.2).
func queryProblem(statement, tool string, err error) *Problem {
	p := &Problem{Source: SourceQuery, StatementID: statement, Component: "Query", ToolName: tool}
	if tools, ok := notFound(err); ok {
		p.Code = "tool-not-found"
		p.Message = `Query tool "` + tool + `" not found`
		if len(tools) > 0 {
			p.Hint = "Available tools: " + strings.Join(tools, ", ")
		}
		return p
	}
	p.Code = "tool-error"
	p.Message = `Query "` + tool + `" failed: ` + err.Error()
	return p
}

func (r *Runtime) settleMutation(id uint64, f *fetch, result Value, err error, fx *effects) {
	fx.redraw = true
	if m := r.mutation(f.statement); m != nil && m.running == id {
		m.running = 0
		if err == nil {
			m.settle("success", result, nil)
			m.problem = nil
		} else {
			m.settle("error", nil, String(err.Error()))
			m.problem = mutationProblem(m.id, f.tool, err)
		}
	}
	if err == nil {
		r.runSteps(f.rest, f.form, fx)
	}
}

// mutationProblem is a failed mutation (spec §6.4, §8.2).
func mutationProblem(statement, tool string, err error) *Problem {
	p := &Problem{Source: SourceMutation, StatementID: statement, Component: "Mutation", ToolName: tool}
	if tools, ok := notFound(err); ok {
		p.Code = "tool-not-found"
		p.Message = `Mutation tool "` + tool + `" not found`
		if len(tools) > 0 {
			p.Hint = "Available tools: " + strings.Join(tools, ", ")
		}
		return p
	}
	p.Code = "tool-error"
	p.Message = `Mutation "` + tool + `" failed: ` + err.Error()
	return p
}

// Tick reports the time: queries whose refresh interval is due fetch again
// (spec §6.1). Call it at the time a [WakeEffect] asked for.
func (r *Runtime) Tick(now time.Time) []Effect {
	r.budget = newBudget()
	r.now = now
	var fx effects
	for _, q := range r.queries {
		if q.next.IsZero() || q.next.After(now) {
			continue
		}
		q.next = time.Time{}
		if q.waiting {
			q.next = now.Add(q.refresh)
			continue
		}
		// A fetch in flight schedules the next refresh when it answers.
		if c := r.cache[q.key]; c == nil || c.inFlight == 0 {
			r.startFetch(q, &fx)
		}
	}
	r.flush(&fx)
	r.wake(&fx, true)
	if fx.redraw {
		fx.add(RedrawEffect{})
	}
	return fx.out
}

// Refresh fetches every query again, as a refresh button does; a failed
// one is retried. A query waiting on another stays waiting.
func (r *Runtime) Refresh() []Effect {
	r.budget = newBudget()
	var fx effects
	for _, q := range r.queries {
		r.invalidate(q, &fx)
	}
	return r.finish(&fx)
}

// SetState writes a $name, as a bound input does (spec §5.2). Queries whose
// args read it run again. The runtime keeps v as it is and hands it out on
// every read, so v must not be modified afterwards.
func (r *Runtime) SetState(name string, v Value) []Effect {
	r.budget = newBudget()
	var fx effects
	r.setState(name, v, &fx)
	r.errors = slices.DeleteFunc(r.errors, func(e fieldError) bool { return e.binding == name })
	return r.finish(&fx)
}

func (r *Runtime) setState(name string, v Value, fx *effects) {
	if r.store.set(name, v, false) {
		fx.redraw = true
		fx.stateChanged = true
	}
}

// Field returns a copy of the value of the field name in form, or at page
// level when form is "" (spec §5.3).
func (r *Runtime) Field(form, name string) Value {
	return copyValue(r.field(form, name))
}

func (r *Runtime) field(form, name string) Value {
	if form == "" {
		return unwrapField(r.store.get(name))
	}
	data, ok := r.store.get(form).(*Map)
	if !ok {
		return nil
	}
	v, _ := data.Get(name)
	return unwrapField(v)
}

// SetField writes the field name of an unbound input as {value,
// componentType} (spec §5.3): under form, or at page level when form is
// "". component is the input's kind, such as "input"; "" leaves
// componentType out. It clears the field's validation error.
func (r *Runtime) SetField(form, component, name string, v Value) []Effect {
	r.budget = newBudget()
	wrapped := NewMap(2)
	wrapped.Set("value", v)
	if component != "" {
		wrapped.Set("componentType", String(component))
	}
	var fx effects
	if form == "" {
		r.setState(name, wrapped, &fx)
	} else {
		data, ok := r.store.get(form).(*Map)
		if ok {
			data = data.Clone()
		} else {
			data = NewMap(1)
		}
		data.Set(name, wrapped)
		r.setState(form, data, &fx)
	}
	r.errors = slices.DeleteFunc(r.errors, func(e fieldError) bool { return e.form == form && e.name == name })
	return r.finish(&fx)
}

// FieldError returns the validation error of the field name in form, from
// the last submit, or "" (spec §5.4).
func (r *Runtime) FieldError(form, name string) string {
	for _, e := range r.errors {
		if e.form == form && e.name == name {
			return e.message
		}
	}
	return ""
}

// Act runs a control's action: plan is the [Plan] its action prop holds, or
// nil for the component's default action, which sends label to the model
// (spec §6.3). form is the form around the control, or "": the events
// carry its fields.
//
// Act never checks the form: which controls submit is the renderer's
// choice, as in lang-core, where the component library validates. A
// submit control calls [Runtime.Validate] first and acts only when it
// passes.
func (r *Runtime) Act(label, form string, plan *Plan) []Effect {
	r.budget = newBudget()
	var fx effects
	if plan == nil {
		fx.add(EventEffect{r.event("continue_conversation", label, NewMap(0), form)})
	} else {
		r.runSteps(plan.steps, form, &fx)
	}
	return r.finish(&fx)
}

// Action is one action of a [Plan] as the conformance fixtures summarize
// it (spec §6.3): Name is the action's name without the '@', and Args:
//   - ToAssistant: the message, and the context when there is one;
//   - OpenUrl: the URL;
//   - Set: the target $name and its value, worked out with the state now;
//   - Reset: the target $names;
//   - Run: the statement name;
//   - a library action: its args in the key order of its params, absent
//     ones null.
type Action struct {
	Name string
	Args List
}

// Actions lists what plan does when it runs, one [Action] per step, for a
// host to show or log a control's action before it runs. A nil plan, a
// component's default action, has none.
func (r *Runtime) Actions(plan *Plan) []Action {
	r.budget = newBudget()
	out := plan.actions(r.lib, r.eval)
	for i := range out {
		out[i].Args, _ = copyValue(out[i].Args).(List)
	}
	return out
}

// actions summarizes p's steps, working Set values out with eval.
func (p *Plan) actions(lib *Library, eval func(node) Value) []Action {
	if p.Len() == 0 {
		return nil
	}
	out := make([]Action, len(p.steps))
	for i, s := range p.steps {
		switch s := s.(type) {
		case toAssistantStep:
			out[i] = Action{"ToAssistant", List{String(s.message)}}
			if s.hasContext {
				out[i].Args = append(out[i].Args, s.context)
			}
		case openURLStep:
			out[i] = Action{"OpenUrl", List{String(s.url)}}
		case setStep:
			out[i] = Action{"Set", List{String(s.target), eval(s.value)}}
		case resetStep:
			targets := make(List, len(s.targets))
			for j, t := range s.targets {
				targets[j] = String(t)
			}
			out[i] = Action{"Reset", targets}
		case runStep:
			out[i] = Action{"Run", List{String(s.statement)}}
		case customStep:
			out[i] = Action{s.name, customArgs(lib, s)}
		}
	}
	return out
}

// customArgs lists a library action's args in the key order of its params.
func customArgs(lib *Library, s customStep) List {
	def := lib.action(s.name)
	if def == nil {
		args := make(List, 0, s.params.Len())
		for _, v := range s.params.All() {
			args = append(args, v)
		}
		return args
	}
	args := make(List, len(def.params))
	for i, p := range def.params {
		args[i], _ = s.params.Get(p.name)
	}
	return args
}

// runSteps runs an action's steps in order (spec §6.3). A mutation run
// suspends the rest until it answers.
func (r *Runtime) runSteps(steps []step, form string, fx *effects) {
	for i, s := range steps {
		switch s := s.(type) {
		case runStep:
			// The queries catch up with earlier @Sets first.
			r.flush(fx)
			if s.mutation {
				r.runMutation(s.statement, steps[i+1:], form, fx)
				return
			}
			if q := r.query(s.statement); q != nil && !fetching(fx, q.id) {
				r.invalidate(q, fx)
			}
		case toAssistantStep:
			params := NewMap(1)
			if s.hasContext {
				params.Set("context", s.context)
			}
			fx.add(EventEffect{r.event("continue_conversation", s.message, params, form)})
		case openURLStep:
			params := NewMap(1)
			params.Set("url", String(s.url))
			fx.add(EventEffect{r.event("open_url", "", params, form)})
		case customStep:
			fx.add(EventEffect{r.event(s.name, "", s.params, form)})
		case setStep:
			// A new value: the stored one is never changed in place.
			r.setState(s.target, r.eval(s.value), fx)
		case resetStep:
			for _, t := range s.targets {
				def, _ := r.prog.State.Get(t)
				if r.store.set(t, def, true) {
					fx.redraw = true
					fx.stateChanged = true
				}
			}
		}
	}
}

// fetching reports a fetch for the query started during this call, which a
// @Run need not repeat.
func fetching(fx *effects, statement string) bool {
	for _, e := range fx.out {
		if f, ok := e.(FetchEffect); ok && !f.Mutation && f.Statement == statement {
			return true
		}
	}
	return false
}

// runMutation runs a mutation with its args evaluated now (spec §6.2). A
// run while it is loading is rejected, which stops the action.
func (r *Runtime) runMutation(statement string, rest []step, form string, fx *effects) {
	m := r.mutation(statement)
	if m == nil || m.status == "loading" {
		return
	}
	var args Value = NewMap(0)
	for _, info := range r.prog.mutations {
		if info.id == statement && info.args != nil {
			args = r.eval(info.args)
		}
	}
	r.lastID++
	id := r.lastID
	m.settle("loading", nil, nil)
	m.running = id
	r.fetches[id] = &fetch{statement: statement, tool: m.tool, mutation: true, rest: rest, form: form}
	fx.add(FetchEffect{ID: id, Statement: statement, Tool: m.tool, Args: copyValue(args), Mutation: true})
	fx.redraw = true
}

// event builds a host event with the form state as of now (spec §6.3),
// copying both, since params belong to a plan that may run again.
func (r *Runtime) event(typ, message string, params *Map, form string) Event {
	var c copier
	return Event{
		Type:                 typ,
		HumanFriendlyMessage: message,
		Params:               c.copy(params).(*Map),
		FormName:             form,
		FormState:            c.copy(r.formState(form)),
	}
}

// formState is what an event carries: the form's fields, or outside a form
// (or for a form with no field set yet) the whole store. It shares the
// store's values.
func (r *Runtime) formState(form string) Value {
	if form != "" {
		if data, ok := r.store.get(form).(*Map); ok {
			out := NewMap(1)
			out.Set(form, data)
			return out
		}
	}
	return r.store.values
}

// Validate checks the fields of form, or the page-level fields outside any
// form when form is "", against their rules (spec §5.4). It returns the
// names of the fields that fail, in the order the tree holds them, and
// nil when all pass. Each failure stays readable with
// [Runtime.FieldError] until the field is written; the form's earlier
// errors are cleared.
//
// A host calls it before [Runtime.Act] for a control that submits a form,
// and when it returns any name, does not act and focuses the first one.
//
// The fields are found in the tree: a form is an element of a component
// named Form with a string name prop, as in the reference libraries, and a
// field is an element inside it with a string name prop and a rules prop. A
// field bound to a $name reads it; another reads its form field, or its
// value prop when unset.
func (r *Runtime) Validate(form string) []string {
	r.errors = slices.DeleteFunc(r.errors, func(e fieldError) bool { return e.form == form })
	root, _ := r.tree()
	if root == nil {
		return nil
	}
	var failed []string
	var visit func(v Value, scope string)
	visit = func(v Value, scope string) {
		switch v := v.(type) {
		case List:
			for _, item := range v {
				visit(item, scope)
			}
		case *Map:
			for _, item := range v.All() {
				visit(item, scope)
			}
		case *Element:
			name, named := v.Prop("name").(String)
			if v.Name == "Form" && named {
				scope = string(name)
			} else if rules := parseRules(v.Prop("rules")); named && len(rules) > 0 {
				if scope == form && !r.checkField(form, string(name), v, rules) {
					failed = append(failed, string(name))
				}
				return
			}
			for _, p := range v.Props.All() {
				visit(p, scope)
			}
		}
	}
	visit(root, "")
	return failed
}

func (r *Runtime) checkField(form, name string, el *Element, rules []rule) bool {
	var value Value
	binding, bound := el.Prop("value").(Binding)
	if bound {
		value = unwrapField(r.store.get(string(binding)))
	} else if value = r.field(form, name); value == nil {
		value = el.Prop("value")
	}
	msg, failed := checkRules(value, rules)
	if failed {
		r.errors = append(r.errors, fieldError{form: form, name: name, binding: string(binding), message: msg})
	}
	return !failed
}

// Tree works out the tree to draw with the current state and results, and
// the runtime problems found doing so (spec §3, §8.2). It is nil when
// nothing renders. The tree is a copy: it shares nothing with the
// [Program], the state store, the query results or an earlier tree.
func (r *Runtime) Tree() (*Element, []Problem) {
	root, problems := r.tree()
	if root == nil {
		return nil, problems
	}
	return copyValue(root).(*Element), problems
}

// tree is Tree without the copy, for the runtime's own reading.
func (r *Runtime) tree() (*Element, []Problem) {
	b := newBudget()
	e := newEvaluator(r.lib, page{r, b}, b)
	root := e.evaluateRoot(r.prog)
	return root, b.problems(e.problems)
}

// Problems returns every problem to report (spec §8): the parser's, the
// runtime's, and failed queries and mutations. While streaming there are
// none: they wait for the end. A call since the last
// [Runtime.SetProgram] that ran out of its budget is reported once, as
// too-large.
func (r *Runtime) Problems() []Problem {
	if r.streaming {
		return nil
	}
	_, problems := r.tree()
	out := slices.Concat(r.prog.Errors, problems)
	if r.overrun && !slices.ContainsFunc(out, func(p Problem) bool { return p.Code == "too-large" }) {
		out = append(out, tooLargeProblem())
	}
	for _, q := range r.queries {
		if q.problem != nil {
			out = append(out, *q.problem)
		}
	}
	for _, m := range r.mutations {
		if m.problem != nil {
			out = append(out, *m.problem)
		}
	}
	return out
}

// QueryStatus reports whether a query is loading, also when it waits on a
// query that is, and whether that load is a refetch, with an earlier
// result shown meanwhile (spec §6.1).
func (r *Runtime) QueryStatus(statement string) (loading, refetching bool) {
	q := r.query(statement)
	if q == nil {
		return false, false
	}
	loading = r.pending(q, nil)
	return loading, loading && q.everFetched
}

func (r *Runtime) pending(q *queryEntry, seen []string) bool {
	if slices.Contains(seen, q.id) {
		return false
	}
	if c := r.cache[q.key]; c != nil && c.inFlight != 0 {
		return true
	}
	if !q.waiting {
		return false
	}
	seen = append(seen, q.id)
	for _, id := range q.waitFor {
		if dep := r.query(id); dep != nil && r.pending(dep, seen) {
			return true
		}
	}
	return false
}

// State returns a copy of the state store: the $names with their values,
// and the form fields (spec §5.1, §5.3).
func (r *Runtime) State() *Map { return copyValue(r.store.values).(*Map) }

// Snapshot returns what to keep with a stored page (prompt.md §7): the
// state the user or an action wrote, not the declared defaults, so a later
// edit's defaults still apply; and the query results read so far. Both are
// copies.
func (r *Runtime) Snapshot() (state *Map, reads map[string]SavedRead) {
	var c copier
	state = NewMap(0)
	for k, v := range r.store.values.All() {
		if !r.store.pristine[k] {
			state.Set(k, c.copy(v))
		}
	}
	reads = make(map[string]SavedRead, len(r.saved)+len(r.queries))
	for id, s := range r.saved {
		reads[id] = SavedRead{Tool: s.Tool, Args: c.copy(s.Args), Value: c.copy(s.Value), At: s.At}
	}
	for _, q := range r.queries {
		if e := r.cache[q.key]; e != nil && e.has {
			reads[q.id] = SavedRead{Tool: q.tool, Args: c.copy(fetchArgs(q.args)), Value: c.copy(e.data), At: e.at}
		}
	}
	return state, reads
}

// Restore applies what [Runtime.Snapshot] returned for a stored page: the
// state goes over the declared defaults (spec §5.1), and each saved read
// shows until its query answers.
func (r *Runtime) Restore(state *Map, reads map[string]SavedRead) []Effect {
	r.budget = newBudget()
	fx := effects{redraw: true}
	for k, v := range state.All() {
		r.setState(k, v, &fx)
	}
	r.saved = maps.Clone(reads)
	return r.finish(&fx)
}

// page is the runtime as the evaluator's host, evaluating what it works
// out on a read, a query's defaults, within b.
type page struct {
	r *Runtime
	b *budget
}

// state reads a $name; a form field reads as its value.
func (p page) state(name string) Value { return unwrapField(p.r.store.get(name)) }

// result reads a mutation as {status, data, error} and a query as its
// latest result, or its defaults before the first (spec §6.1, §6.2). A
// statement of no program synced yet, such as any while the first stream
// runs, reads null.
func (p page) result(name string) Value {
	r := p.r
	if m := r.mutation(name); m != nil {
		return m.result
	}
	if q := r.query(name); q != nil {
		if c := r.shown(q); c != nil {
			return c.data
		}
		if s, ok := r.saved[name]; ok && s.Tool == q.tool && Equal(s.Args, fetchArgs(q.args)) {
			return s.Value
		}
	}
	return r.defaults.get(name, func(n node) Value { return newEvaluator(r.lib, p, p.b).eval(n, false) })
}

// queryDefaults holds the queries' defaults (spec §6.1), each worked out
// on its first read and then kept, so every read of a query before its
// first result is the same object, as in lang-core's query manager. A
// query's defaults may read another query's, declared before or after it
// (spec §2.3), so they never depend on statement order. A read that closes
// a loop of defaults reads null, as a reference that closes a cycle does
// (spec §2.3); lang-core's conformance runner recurses there until its
// stack overflows.
type queryDefaults struct {
	queries []queryInfo
	// at indexes queries by name.
	at     map[string]int
	values map[string]Value
}

func newQueryDefaults(queries []queryInfo) queryDefaults {
	d := queryDefaults{
		queries: queries,
		at:      make(map[string]int, len(queries)),
		values:  make(map[string]Value, len(queries)),
	}
	for i := range queries {
		d.at[queries[i].id] = i
	}
	return d
}

// get returns the defaults of query id, working them out with eval on the
// first read since they were last forgotten. A statement that is no query
// reads null.
func (d queryDefaults) get(id string, eval func(node) Value) Value {
	if v, ok := d.values[id]; ok {
		return v
	}
	i, ok := d.at[id]
	if !ok {
		return nil
	}
	// Set first: a read from within them closes a loop.
	d.values[id] = nil
	v := eval(d.queries[i].defaults)
	d.values[id] = v
	return v
}

// forget drops the defaults worked out: the state or the results they read
// may have changed.
func (d queryDefaults) forget() { clear(d.values) }

func (p page) function(name string, args *Map) (Value, error) {
	fn := p.r.Functions[name]
	if fn == nil {
		return nil, nil
	}
	return fn(args)
}

// eval evaluates an expression of the program with the current state and
// results, within the current call's budget. Its problems are dropped, as
// lang-core drops those outside a prop.
func (r *Runtime) eval(n node) Value {
	if n == nil {
		return nil
	}
	v := newEvaluator(r.lib, page{r, r.budget}, r.budget).eval(n, false)
	if r.budget.exhausted() {
		r.overrun = true
	}
	return v
}

func (r *Runtime) query(id string) *queryEntry { return r.queryIDs[id] }

func (r *Runtime) mutation(id string) *mutationEntry { return r.mutationIDs[id] }

// shown is the cache entry whose result a query shows: its current key's,
// else while that loads the previous key's. It is nil before any.
func (r *Runtime) shown(q *queryEntry) *cacheEntry {
	if c := r.cache[q.key]; c != nil && c.has {
		return c
	}
	if q.prevKey == "" {
		return nil
	}
	if c := r.cache[q.prevKey]; c != nil && c.has {
		return c
	}
	return nil
}

// syncMutations registers the program's mutations (spec §6.2). One whose
// tool changed goes back to idle.
func (r *Runtime) syncMutations() {
	if r.streaming {
		return
	}
	infos := r.prog.mutations
	declared := make(map[string]bool, len(infos))
	for _, info := range infos {
		declared[info.id] = true
	}
	r.mutations = slices.DeleteFunc(r.mutations, func(m *mutationEntry) bool {
		if declared[m.id] {
			return false
		}
		delete(r.mutationIDs, m.id)
		return true
	})
	for _, info := range infos {
		tool := ""
		if info.tool != nil {
			tool = toString(r.eval(info.tool))
		}
		switch m := r.mutation(info.id); {
		case m == nil:
			m = &mutationEntry{id: info.id, tool: tool}
			m.settle("idle", nil, nil)
			r.mutations = append(r.mutations, m)
			r.mutationIDs[m.id] = m
		case m.tool != tool:
			m.tool, m.problem = tool, nil
			m.settle("idle", nil, nil)
		}
	}
}

// syncQueries registers the program's queries and fetches each whose tool
// or args changed (spec §6.1). It works out every query, or with changed
// set, only those reading the results of the queries in it, which a fetch
// answered. A query reading another is worked out again when the result
// that one shows changes, a bounded number of rounds.
func (r *Runtime) syncQueries(fx *effects, changed []*queryEntry) {
	if r.streaming {
		return
	}
	infos := r.prog.queries
	if r.synced != r.prog {
		r.synced = r.prog
		r.dropQueries(infos)
		r.defaults = newQueryDefaults(infos)
		r.readers = make(map[string][]int)
		for i := range infos {
			for _, id := range infos[i].waitsFor {
				r.readers[id] = append(r.readers[id], i)
			}
		}
	}
	readers := r.readers
	dirty := make([]bool, len(infos))
	if changed == nil {
		for i := range dirty {
			dirty[i] = true
		}
	}
	for _, q := range changed {
		for _, i := range readers[q.id] {
			dirty[i] = true
		}
	}
	next := make([]bool, len(infos))
	for round := 0; round <= len(infos) && slices.Contains(dirty, true); round++ {
		// The defaults may read results the last round changed.
		r.defaults.forget()
		for i := range infos {
			if !dirty[i] {
				continue
			}
			info := &infos[i]
			var before *cacheEntry
			if q := r.query(info.id); q != nil {
				before = r.shown(q)
			}
			q := r.applyQuery(info, fx)
			if r.shown(q) != before {
				for _, j := range readers[info.id] {
					next[j] = true
				}
			}
		}
		dirty, next = next, dirty
		clear(next)
	}
}

// dropQueries unregisters the queries the program no longer has.
func (r *Runtime) dropQueries(infos []queryInfo) {
	declared := make(map[string]bool, len(infos))
	for i := range infos {
		declared[infos[i].id] = true
	}
	var dropped []*queryEntry
	r.queries = slices.DeleteFunc(r.queries, func(q *queryEntry) bool {
		if declared[q.id] {
			return false
		}
		dropped = append(dropped, q)
		delete(r.queryIDs, q.id)
		return true
	})
	for _, q := range dropped {
		r.cleanup(q.key)
		r.cleanup(q.prevKey)
	}
}

// maxRefresh bounds a refresh interval, so a huge one cannot overflow.
const maxRefresh = 100 * 365 * 24 * time.Hour

// applyQuery works q out with the current state and results, and fetches
// it when nothing is cached or in flight for its key. It returns the
// registered query.
func (r *Runtime) applyQuery(info *queryInfo, fx *effects) *queryEntry {
	tool := ""
	if info.tool != nil {
		tool = toString(r.eval(info.tool))
	}
	args := r.eval(info.args)
	var interval time.Duration
	if info.refresh != nil {
		if secs := toNumber(r.eval(info.refresh)); secs > 0 {
			interval = time.Duration(math.Min(secs*float64(time.Second), float64(maxRefresh)))
		}
	}
	key := r.queryKey(tool, args, info.deps)

	q := r.query(info.id)
	if q == nil {
		q = &queryEntry{id: info.id}
		r.queries = append(r.queries, q)
		r.queryIDs[q.id] = q
	} else if q.key != key {
		// The result shown stays until the new key's arrives (spec §6.1):
		// the old key's, or when that has none yet, the one shown already.
		// lang-core keeps only the old key, so a second change while
		// loading falls back to the defaults.
		keep, drop := q.key, q.prevKey
		if r.cache[keep] == nil || !r.cache[keep].has {
			if c := r.cache[drop]; c != nil && c.has {
				keep, drop = drop, keep
			}
		}
		q.prevKey = keep
		defer r.cleanup(drop)
	}
	q.tool, q.args, q.key = tool, args, key
	q.waitFor = info.waitsFor
	q.waiting = slices.Contains(r.prog.cycles, q.id) || slices.ContainsFunc(q.waitFor, func(id string) bool {
		dep := r.query(id)
		return dep == nil || r.shown(dep) == nil
	})
	if q.waiting {
		return q
	}
	c := r.cache[key]
	if c == nil || !c.has && !c.failed && c.inFlight == 0 {
		r.startFetch(q, fx)
		c = r.cache[key]
	}
	if interval != q.refresh {
		q.refresh = interval
		q.next = time.Time{}
		// An answer in flight schedules it; so would the first fetch.
		if interval > 0 && c.inFlight == 0 && !r.now.IsZero() {
			q.next = r.now.Add(interval)
		}
	}
	return q
}

// queryKey identifies what a query asks: its tool, its args and the values
// of the $names they read, objects with sorted keys.
func (r *Runtime) queryKey(tool string, args Value, deps []string) string {
	b := appendJSONString(nil, tool)
	b = append(b, 0)
	b = appendStable(b, args)
	if len(deps) > 0 {
		values := NewMap(len(deps))
		for _, name := range deps {
			values.Set(name, page{r, r.budget}.state(name))
		}
		b = append(b, 0)
		b = appendStable(b, values)
	}
	return string(b)
}

// appendStable writes v as JSON with object keys sorted and NaN and the
// infinities told apart.
func appendStable(b []byte, v Value) []byte {
	switch v := v.(type) {
	case Number:
		switch f := float64(v); {
		case math.IsNaN(f):
			return append(b, `"__NaN__"`...)
		case math.IsInf(f, 1):
			return append(b, `"__Inf__"`...)
		case math.IsInf(f, -1):
			return append(b, `"__-Inf__"`...)
		}
	case List:
		b = append(b, '[')
		for i, item := range v {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendStable(b, item)
		}
		return append(b, ']')
	case *Map:
		b = append(b, '{')
		for i, k := range slices.Sorted(slices.Values(v.Keys())) {
			if i > 0 {
				b = append(b, ',')
			}
			item, _ := v.Get(k)
			b = appendJSONString(b, k)
			b = append(b, ':')
			b = appendStable(b, item)
		}
		return append(b, '}')
	}
	return appendJSON(b, v)
}

// fetchArgs is what a fetch passes: the args, or {} without any.
func fetchArgs(args Value) Value {
	if args == nil {
		return NewMap(0)
	}
	return args
}

// startFetch hands q's call to the host.
func (r *Runtime) startFetch(q *queryEntry, fx *effects) {
	c := r.cache[q.key]
	if c == nil {
		c = &cacheEntry{}
		r.cache[q.key] = c
	}
	r.lastID++
	c.inFlight = r.lastID
	r.fetches[r.lastID] = &fetch{statement: q.id, key: q.key, tool: q.tool}
	fx.add(FetchEffect{ID: r.lastID, Statement: q.id, Tool: q.tool, Args: copyValue(fetchArgs(q.args))})
	fx.redraw = true
}

// invalidate fetches q again: at once, or after the fetch in flight.
func (r *Runtime) invalidate(q *queryEntry, fx *effects) {
	if q.waiting {
		return
	}
	if c := r.cache[q.key]; c != nil && c.inFlight != 0 {
		q.needsRefetch = true
		return
	}
	r.startFetch(q, fx)
}

// cleanup drops the cached result for key once no query uses it.
func (r *Runtime) cleanup(key string) {
	if key == "" {
		return
	}
	for _, q := range r.queries {
		if q.key == key || q.prevKey == key {
			return
		}
	}
	delete(r.cache, key)
}

// wake asks for a [WakeEffect] at the next refresh: when it moved, or with
// always set, whenever there is one.
func (r *Runtime) wake(fx *effects, always bool) {
	var at time.Time
	for _, q := range r.queries {
		if !q.next.IsZero() && (at.IsZero() || q.next.Before(at)) {
			at = q.next
		}
	}
	if !at.IsZero() && (always || !at.Equal(r.wakeAt)) {
		fx.add(WakeEffect{At: at})
	}
	r.wakeAt = at
}
