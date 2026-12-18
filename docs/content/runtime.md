---
title: Runtime and effects
description: Run tools, send events, validate forms and store pages, with the host in charge of every side effect.
sidebar:
  icon: cpu
---

A `Runtime` runs one rendered response. It holds the state store, runs button actions and the query and mutation lifecycles, and works out the tree to draw. It is synchronous and does no I/O. Every call that changes the page returns the effects the host must carry out.

## Carry out effects

```go
// serve carries out what the runtime asks for. The runtime never calls a
// tool, opens a URL or talks to the model itself.
func serve(page *openuilang.Runtime, effects []openuilang.Effect) {
	for len(effects) > 0 {
		var next []openuilang.Effect
		for _, effect := range effects {
			switch e := effect.(type) {
			case openuilang.FetchEffect: // a Query or Mutation wants its tool
				result, err := callTool(e.Tool, e.Args, e.Mutation)
				next = append(next, page.Deliver(e.ID, result, err, time.Now())...)
			case openuilang.WakeEffect: // a query refreshes at e.At
				wakeAt(e.At) // then call page.Tick(time.Now())
			case openuilang.EventEffect: // @ToAssistant, @OpenUrl, library actions
				send(e.Event)
			case openuilang.RedrawEffect:
				redraw() // page.Tree() changed
			}
		}
		effects = next
	}
}
```

`callTool`, `wakeAt`, `send` and `redraw` are your app's.

| Effect | Comes from | The host |
| --- | --- | --- |
| `FetchEffect` | A `Query` whose args changed, `@Run`, `Refresh`, `Tick` | Calls `Tool` with `Args`, then `Deliver(ID, …)` |
| `WakeEffect` | A query with a refresh interval | Calls `Tick` at `At`. A later one replaces an earlier one |
| `EventEffect` | `@ToAssistant`, `@OpenUrl`, a library action, a default action | Sends the `Event` where it belongs |
| `RedrawEffect` | Anything that changed what the page shows | Draws `Tree()` again |

## Tools

A program reads data with `Query` and writes it with `Mutation`, both naming a tool. With the spec's [fixture library](https://github.com/Aniket-508/openui-go/blob/main/openui-lang/testdata/fixtures/1.0/library.json), which has inputs and metrics:

```text tickets.oui
root = Stack([filter, Metric("Open tickets", @Count(tickets.rows)), create])
$status = "open"
filter = Input("status", "Status", $status)
tickets = Query("listTickets", {status: $status}, {rows: []}, 30)
newTicket = Mutation("createTicket", {title: "Bug"})
create = Button("Create", Action([@Run(newTicket), @Run(tickets)]))
```

When the stream ends, `tickets` asks for `listTickets` with `{status: "open"}` and shows its defaults, `{rows: []}`, until the answer comes. The `30` refreshes it every 30 seconds. Typing in `filter` writes `$status`, and the query asks again with the new args.

Hand each answer to `Deliver` with the effect's `ID`, the result as a `Value`, or the error the tool failed with. Build the result with `ParseJSON` from a tool's JSON, or `FromGo` from Go values. For a tool you don't have, answer `openuilang.ErrToolNotFound`, or a `ToolNotFoundError` listing the tools you do have, which become the hint the model sees.

Calls may run at the same time and answer in any order. An answer for args that have changed since is dropped. The `Runtime` is not safe for concurrent use, so call tools on other goroutines and deliver on the one that owns it:

```go
type answer struct {
	id     uint64
	result openuilang.Value
	err    error
}

// fetch calls the tool on its own goroutine. The UI goroutine reads answers
// and calls page.Deliver(a.id, a.result, a.err, time.Now()).
func fetch(e openuilang.FetchEffect, answers chan<- answer) {
	go func() {
		result, err := callTool(e.Tool, e.Args, e.Mutation)
		answers <- answer{e.ID, result, err}
	}()
}
```

`QueryStatus(statement)` reports whether a query is loading, and whether that load is a refetch with the earlier result still shown. `Refresh` fetches every query again, as a refresh button does.

A `@Run` of a mutation holds the rest of its action until `Deliver` answers. A failed mutation stops it. Tool failures show up in `Problems` for the model.

## Events

`EventEffect` carries an `Event`. Its `Type` is `continue_conversation` for `@ToAssistant` and default actions, `open_url` for `@OpenUrl`, or the name of a library action. It marshals to the wire shape of spec §6.3:

```json
{
  "type": "continue_conversation",
  "humanFriendlyMessage": "Sign me up",
  "params": {},
  "formName": "signup",
  "formState": {
    "signup": {
      "email": { "value": "ada@example.com", "componentType": "input" }
    }
  }
}
```

`Params` holds `@ToAssistant`'s context, `@OpenUrl`'s `url`, or a library action's arguments by param name. Inside a form, `FormState` holds that form's fields; outside one, the whole state store. The event is yours: it shares nothing with the runtime.

## Inputs

An input bound to a variable holds a `Binding` in its value prop, such as `"$status"`. Write edits back with `SetState`. An unbound input writes its form field with `SetField`:

```go
// typed writes what the user typed into an input.
func typed(page *openuilang.Runtime, form string, input *openuilang.Element, text string) []openuilang.Effect {
	if b, ok := input.Prop("value").(openuilang.Binding); ok {
		return page.SetState(string(b), openuilang.String(text))
	}
	name, _ := input.Prop("name").(openuilang.String)
	return page.SetField(form, "input", string(name), openuilang.String(text))
}
```

`form` is the name of the `Form` around the input, or `""` at page level. `"input"` becomes the field's `componentType` in events. `Field` reads a field back and `State` copies the whole store.

## Validate and act

A click passes the `Plan` the control's action prop holds to `Act`. Which buttons submit a form is the renderer's choice, so `Act` never validates. A submit button calls `Validate` first:

```go
// submit runs a form's submit button: validate first, then act.
func submit(page *openuilang.Runtime, form, label string, plan *openuilang.Plan) {
	if failed := page.Validate(form); len(failed) > 0 {
		focus(failed[0]) // page.FieldError(form, failed[0]) says why
		return
	}
	serve(page, page.Act(label, form, plan))
}
```

`Validate` returns the failing field names in tree order. Each message stays readable with `FieldError` until the field is written. A field's rules run in order and the first failure shows. Empty values only fail `required`.

| Rule | Passes when |
| --- | --- |
| `required: true` | Not empty. A group with nothing checked is empty. |
| `email: true` | Looks like an email. |
| `url: true` | An absolute URL, like `https://example.com`. |
| `numeric: true` | A number, or text that starts with one. |
| `min`, `max` | A number within the inclusive bounds. |
| `minLength`, `maxLength` | Length in UTF-16 code units within the bounds. |
| `pattern` | The JavaScript regular expression matches. A pattern that can't compile passes every value. |

A `nil` plan is the component's default action: it sends `label` to the model. `Actions(plan)` lists what a plan does without running it, for a host that shows or logs an action first.

## Library functions

A library can declare its own functions, called as `@Name(…)`. The runtime calls the Go implementation you register by name, with the arguments checked against the function's params:

```go
page.Functions = map[string]openuilang.Function{
	"Upper": func(args *openuilang.Map) (openuilang.Value, error) {
		text, _ := args.Get("text")
		s, _ := text.(openuilang.String)
		return openuilang.String(strings.ToUpper(string(s))), nil
	},
}
```

A function without an implementation evaluates to null, as in lang-core.

## Store and restore a page

`Snapshot` returns what to keep with a stored page: the state the user or an action wrote, not the declared defaults, and the query results read so far. `WriteMessage` and `ReadMessage` write and read the stored message format of prompt.md §7, with the program between marker lines:

```go
// store keeps a finished response with what the user changed.
func store(page *openuilang.Runtime, lib *openuilang.Library, source string) string {
	state, _ := page.Snapshot()
	attrs := openuilang.NewMap(1)
	attrs.Set("library", openuilang.String(lib.ID()+"@"+lib.Version()))
	return openuilang.WriteMessage(openuilang.Message{Content: source, Context: state, Attributes: attrs, End: true})
}

// load shows a stored response again, with the user's changes.
func load(lib *openuilang.Library, raw string) *openuilang.Runtime {
	m := openuilang.ReadMessage(raw, false)
	page := openuilang.NewRuntime(lib)
	page.SetProgram(openuilang.Parse(m.Content, lib), true)
	state, _ := m.Context.(*openuilang.Map)
	page.Restore(state, nil)
	serve(page, page.EndStream())
	return page
}
```

```text
]]>openui:content?library=demo%401.0.0
root = Stack([label, add])
$count = 0
label = Text("Clicked " + $count + " times")
add = Button("Add", @Set($count, $count + 1))
]]>openui:context
{"$count":1}
]]>openui:end
```

The context section is yours to define; this stores the state there. `load` sets the program as streaming so no query runs before `Restore` puts the state back. To show the last results until the queries answer, keep the `reads` from `Snapshot` too and pass them to `Restore`. `ReadMessage` with `streaming` set reads a message still arriving, and holds back a last line that may grow into a marker.
