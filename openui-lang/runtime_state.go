package openuilang

import (
	"maps"
	"slices"
	"time"
)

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
