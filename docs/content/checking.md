---
title: Check model output
description: Validate a program against your library and a policy, and phrase the problems for the model to fix.
sidebar:
  label: Checking model output
  icon: shield-check
---

`Check` parses a program against a library and returns every problem it finds, without a UI or a runtime. Use it on a server before a reply reaches a client, in tests for your prompts, or to ask the model for a fix.

## Check a reply

```go
policy := openuilang.Policy{
	NoMutations: true,
	Tools:       []string{"listTickets"},
	Hint:        "Link to the tracker instead.",
}
_, problems := openuilang.Check(`root = Stack([title, Card("Open"), count, create])
title = Text()
tickets = Query("listOrders", {}, {rows: []})
count = Text("Open: " + @Count(tickets.rows))
newTicket = Mutation("createTicket", {title: "Bug"})
create = Button("Create", @Run(newTicket))`, lib, policy)
fmt.Println(openuilang.FormatProblems(problems))
```

With the [quickstart](/quickstart)'s library, it prints one line per problem:

```text
title: [missing-required] at /text missing required field "/text" — signature: Text(text*: string) (Signature: Text(text*) — * marks required)
root: [unknown-component] Unknown component "Card" — not found in catalog or builtins. Available components: Stack, Text, Button (Available components: Stack, Text, Button)
tickets: [unknown-tool] at /tool Unknown data tool "listOrders" (Tools: listTickets)
newTicket: [not-allowed] Mutation is not allowed here (Link to the tracker instead.)
```

The page still renders through all four: an invalid statement or component is dropped, and the rest stays. `Check` returns the `*Program` too, so you can look at what survived.

`Check` reports the parser's problems, the runtime's with state and query results at their defaults, and what the policy forbids. Library functions aren't run; they read as null. Parsing and evaluating share one [step budget](/limits).

## Set a policy

The zero `Policy` allows everything, as OpenUI specifies.

| Field | Forbids | Reported as |
| --- | --- | --- |
| `NoMutations` | `Mutation` statements | `not-allowed` |
| `NoRun` | `@Run` | `not-allowed` |
| `Tools` | A `Query` of a tool not in the list. `nil` allows any tool; an empty list allows none | `unknown-tool` |
| `Hint` | | Told to the model with a forbidden `Mutation` or `@Run` |

A policy is for model output. The host still decides which tools actually run: it carries out every [fetch](/runtime#tools) itself.

## Ask the model to fix it

```go
// review checks a finished reply. It returns the feedback for the model,
// or "" when the reply is fine.
func review(lib *openuilang.Library, reply string, policy openuilang.Policy) string {
	_, problems := openuilang.Check(reply, lib, policy)
	return openuilang.FormatProblems(problems)
}
```

`FormatProblems` writes `statement: [code] at path message (hint)`, leaving out the parts a problem lacks. To send the structured list of spec §8.3 instead, marshal the problems with `encoding/json`:

```json
{
  "source": "parser",
  "code": "missing-required",
  "statementId": "title",
  "component": "Text",
  "path": "/text",
  "message": "missing required field \"/text\" — signature: Text(text*: string)",
  "hint": "Signature: Text(text*) — * marks required"
}
```

## Problems

A `Problem` has the fields above plus `ToolName` for tool failures and `Severity`, which is `warning` for a problem the page renders through (today only the fallback entry's `no-root`). `Fatal` reports a problem that leaves nothing to render, such as `parse-failed`.

| Code | Means |
| --- | --- |
| `unknown-component` | Not in the library. The component is dropped. |
| `missing-required`, `null-required` | A required prop is absent or null. Its schema default fills it, or the component is dropped. |
| `type-mismatch` | An argument doesn't match the prop's type or enum. |
| `excess-args` | More arguments than props. The extra ones are dropped. |
| `inline-reserved` | `Query` or `Mutation` used as a value. |
| `unknown-function` | `@Name` is not a built-in, an action or a library function. It reads as null. |
| `query-cycle` | Queries read each other's results. They keep their defaults. |
| `no-root` | No usable entry. |
| `parse-failed`, `parse-exception` | Nothing could be parsed. Fatal. |
| `runtime-error` | Evaluating a prop failed. It becomes null. |
| `tool-not-found`, `tool-error` | A query or mutation failed. Reported by `Runtime.Problems`. |
| `not-allowed`, `unknown-tool` | The policy forbids it. |
| `too-deep`, `too-large` | The program passed a [limit](/limits) and was cut off. |

The full list is in [spec §8.2](https://github.com/thesysdev/openui/blob/main/spec/language.md#82-error-codes).
