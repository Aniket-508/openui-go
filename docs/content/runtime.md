---
title: Runtime and effects
description: Run tools, send events, validate forms and store pages, with the host in charge of every side effect.
sidebar:
  icon: cpu
---

A `Runtime` runs one rendered response. It holds the state store, runs button actions and the query and mutation lifecycles, and works out the tree to draw. It is synchronous and does no I/O. Every call that changes the page returns the effects the host must carry out.

## Carry out effects

For a [streamed reply](/streaming), pass `true` to `SetProgram` through the final `serve(page, page.SetProgram(s.End(), true))`, then call `serve(page, page.EndStream())` to start queries. For a complete program or an edit, `serve(page, page.SetProgram(p, false))` starts queries immediately. Don't wait for `EndStream()` in that case: it won't return those fetches again.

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
				wakeAt(e.At) // then serve(page, page.Tick(time.Now()))
			case openuilang.EventEffect: // @ToAssistant, @OpenUrl, library actions
				e.FormState = nil // don't forward page state by default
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
| `EventEffect` | `@ToAssistant`, `@OpenUrl`, a library action, a default action | [Filters the event](/runtime#events) and sends it where it belongs |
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
// and calls serve(page, page.Deliver(a.id, a.result, a.err, time.Now())).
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

**A form name is not a privacy boundary.** `Event.FormState` contains only the named form when the store has a field map under that name. Otherwise it contains the **whole state store**, including other forms and `$variables`. This happens outside a form, before a named form's first `SetField`, and for forms with only bound inputs: `SetState` writes variables, not a form entry.

Before sending an event to a model or another service, select only the fields and parameters that recipient may see. The event is a copy, so you can clear `FormState` as in `serve` above without changing the page.

`EventEffect` carries an `Event`. Its `Type` is `continue_conversation` for `@ToAssistant` and default actions, `open_url` for `@OpenUrl`, or the name of a library action. Here's the wire shape (spec §6.3) after writing an unbound field in `signup`, before filtering:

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

`Params` holds `@ToAssistant`'s context, `@OpenUrl`'s `url`, or a library action's arguments by param name.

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

For arbitrary UTF-8 model output and JSON state, store the `Message` itself with Go's `encoding/json`. It keeps marker text inside strings and preserves a string context like `openuilang.String("null")` as a string. Don't pass the JSON through `ReadMessage` or `WriteMessage`.

`Snapshot` returns the state the user or an action wrote, not the declared defaults, and the query results read so far. This host keeps just the state in `Context`. It writes one finished response per record, using `io.Writer` and `io.Reader` so the same code works with a file or a buffer:

```go
func store(w io.Writer, page *openuilang.Runtime, source string) error {
	state, _ := page.Snapshot()
	return json.NewEncoder(w).Encode(openuilang.Message{
		Content: source, Context: state, End: true,
	})
}

// Use the same library that parsed the original response.
func load(r io.Reader, lib *openuilang.Library) (*openuilang.Runtime, error) {
	var m openuilang.Message
	if err := json.NewDecoder(r).Decode(&m); err != nil {
		return nil, err
	}
	state, ok := m.Context.(*openuilang.Map)
	if !m.End || !ok {
		return nil, errors.New("expected a finished response with a state object")
	}
	page := openuilang.NewRuntime(lib)
	serve(page, page.SetProgram(openuilang.Parse(m.Content, lib), true))
	serve(page, page.Restore(state, nil))
	serve(page, page.EndStream())
	return page, nil
}
```

`load` uses streaming mode deliberately: no query should start with the declared defaults before `Restore` puts the user's values back. To show the last query results while waiting for new ones, keep the `reads` from `Snapshot` too and pass them to `Restore`.

## Marker format

Use `WriteMessage` and `ReadMessage` to interoperate with lang-core (prompt.md §7). In that format, a message looks like this:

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

`ReadMessage(raw, true)` holds back a last line that may grow into a marker. Use `ReadMessage(raw, false)` for a complete message.

**This format can't round-trip arbitrary input.** It doesn't escape marker lines in content or text context. A retry marker such as `]]>openui:content?x=1` can start a new section even mid-line, including inside a JSON state string. The last content section wins. A top-level string context is written as raw text and read as JSON if possible, so `openuilang.String("123")` becomes a number and `openuilang.String("null")` becomes `nil`. Use the JSON storage path above when those values must survive unchanged.
