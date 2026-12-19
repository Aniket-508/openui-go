package openuilang

import (
	"errors"
	"strings"
	"time"
)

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
	// componentType}}}. Outside a form, or when the form has no stored
	// fields (including a form with only bound inputs), it is the whole
	// state store. Filter it before forwarding to an external recipient.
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
