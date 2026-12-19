package openuilang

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
	before := r.lastID
	for i, s := range steps {
		switch s := s.(type) {
		case runStep:
			// The queries catch up with earlier @Sets first.
			r.flush(fx)
			if s.mutation {
				r.runMutation(s.statement, steps[i+1:], form, fx)
				return
			}
			if q := r.query(s.statement); q != nil {
				r.invalidate(q, before, fx)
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
