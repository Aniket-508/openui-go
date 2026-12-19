package openuilang

import (
	"slices"
	"time"
)

// Function implements one of the library's own functions (spec §3.6). It
// gets the args checked against the function's params schema, by param
// name.
type Function func(args *Map) (Value, error)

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
	timers      refreshQueue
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

// fetch is a call handed to the host and not answered yet.
type fetch struct {
	statement, key, tool string
	mutation             bool
	// rest is what is left of the action that ran the mutation, run when it
	// succeeds, in form.
	rest []step
	form string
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
	r.wake(fx)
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
// otherwise queries whose tool or args changed run immediately (spec §6.1).
// Handle the returned effects: with streaming false no EndStream is needed.
func (r *Runtime) SetProgram(p *Program, streaming bool) []Effect {
	if p == nil {
		p = emptyProgram(false)
	}
	r.budget, r.overrun = newBudget(), false
	if streaming && !r.streaming {
		// An old action cannot continue against a partially replaced page.
		for _, m := range r.mutations {
			if m.running != 0 {
				r.resetMutation(m)
			}
		}
	}
	r.prog = p
	r.streaming = streaming
	r.store.initialize(p.State)
	fx := effects{redraw: true}
	r.syncMutations()
	r.syncQueries(&fx, nil)
	return r.finish(&fx)
}

// EndStream finishes a program set with streaming true and starts its
// queries (spec §4.6, §6.1).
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
	v := r.defaults.get(name, func(n node) Value { return newEvaluator(r.lib, p, p.b).eval(n, false) })
	if p.b.exhausted() {
		// A truncated default must not become a valid value on the next call.
		r.defaults.forget()
	}
	return v
}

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
