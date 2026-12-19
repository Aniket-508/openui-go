package openuilang

import (
	"slices"
	"strings"
)

// mutationEntry is a registered mutation (spec §6.2).
type mutationEntry struct {
	id, tool string
	args     node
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

func (r *Runtime) settleMutation(id uint64, f *fetch, result Value, err error, fx *effects) {
	m := r.mutation(f.statement)
	if m == nil || m.running != id {
		return
	}
	fx.redraw = true
	m.running = 0
	if err != nil {
		m.settle("error", nil, String(err.Error()))
		m.problem = mutationProblem(m.id, f.tool, err)
		return
	}
	m.settle("success", result, nil)
	m.problem = nil
	r.runSteps(f.rest, f.form, fx)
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

// runMutation runs a mutation with its args evaluated now (spec §6.2). A
// run while it is loading is rejected, which stops the action.
func (r *Runtime) runMutation(statement string, rest []step, form string, fx *effects) {
	m := r.mutation(statement)
	if r.streaming || m == nil || m.status == "loading" {
		return
	}
	var args Value = NewMap(0)
	if m.args != nil {
		args = r.eval(m.args)
	}
	r.lastID++
	id := r.lastID
	m.settle("loading", nil, nil)
	m.running = id
	r.fetches[id] = &fetch{statement: statement, tool: m.tool, mutation: true, rest: rest, form: form}
	fx.add(FetchEffect{ID: id, Statement: statement, Tool: m.tool, Args: copyValue(args), Mutation: true})
	fx.redraw = true
}

func (r *Runtime) mutation(id string) *mutationEntry { return r.mutationIDs[id] }

// resetMutation also releases the suspended action. Late deliveries for its
// old ID then have no effect, even if a new mutation reuses the name.
func (r *Runtime) resetMutation(m *mutationEntry) {
	delete(r.fetches, m.running)
	m.running, m.problem = 0, nil
	m.settle("idle", nil, nil)
}

// syncMutations registers the program's mutations (spec §6.2). A changed
// tool or argument expression defines a different mutation.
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
		delete(r.fetches, m.running)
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
			m = &mutationEntry{id: info.id, tool: tool, args: info.args}
			m.settle("idle", nil, nil)
			r.mutations = append(r.mutations, m)
			r.mutationIDs[m.id] = m
		case m.tool != tool || !nodesEqual(m.args, info.args):
			m.tool, m.args = tool, info.args
			r.resetMutation(m)
		}
	}
}
