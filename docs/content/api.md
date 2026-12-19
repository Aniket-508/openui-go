---
title: API at a glance
description: The types and functions of package openuilang, by task, with links to pkg.go.dev.
sidebar:
  icon: braces
---

The full reference, with runnable examples, is on [pkg.go.dev](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang).

```go
import openuilang "github.com/Aniket-508/openui-go/openui-lang"
```

## By task

| Type or function | Use it to |
| --- | --- |
| [`ParseLibrary`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#ParseLibrary), [`NewLibrary`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#NewLibrary), [`Library`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Library) | Read a [LibrarySpec](/library-spec): components, prop schemas, functions and actions |
| [`Parse`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Parse), [`NewStream`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#NewStream), [`Program`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Program) | Parse a whole program or a [stream](/streaming) of chunks; list its statements, queries and mutations |
| [`NewRuntime`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#NewRuntime), [`Runtime`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Runtime), [`Effect`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Effect), [`Event`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Event) | Evaluate the tree with state and query results, validate forms, [run actions](/runtime) |
| [`Runtime.Snapshot`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Runtime.Snapshot), [`Runtime.Restore`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Runtime.Restore), [`Message`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Message) | [Store a response](/runtime#store-and-restore-a-page) with its state as JSON and bring it back |
| [`ReadMessage`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#ReadMessage), [`WriteMessage`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#WriteMessage) | Exchange messages in [lang-core's marker format](/runtime#marker-format) |
| [`Merge`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Merge) | Apply an [edit-mode](/editing) patch |
| [`Check`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Check), [`Policy`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Policy), [`FormatProblems`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#FormatProblems) | [Validate a program](/checking) against a library and a policy, with problems phrased for the model |
| [`Library.SystemPrompt`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Library.SystemPrompt), [`PromptOptions`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#PromptOptions) | Write the [system prompt](/system-prompt) |
| [`IsReserved`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#IsReserved) | Refuse component names the language keeps for itself |

## Runtime methods

| Method | Does |
| --- | --- |
| `SetProgram(p, streaming)` | `true` defers queries; `false` starts them immediately and returns their effects |
| `EndStream()` | Starts queries after `SetProgram(s.End(), true)`; not needed for a batch parse |
| `Tree()` | Returns the evaluated tree to draw, and its problems |
| `Act(label, form, plan)` | Runs a control's action; [filter event state](/runtime#events) before forwarding it |
| `Actions(plan)` | Lists what a plan does, without running it |
| `Validate(form)`, `FieldError(form, name)` | Checks a form's rules and reads a field's error |
| `SetState(name, v)`, `SetField(form, component, name, v)` | Writes a bound input's variable, or an unbound input's field |
| `State()`, `Field(form, name)` | Reads the state store or one field |
| `Deliver(id, result, err, now)` | Hands over a tool's answer |
| `Tick(now)`, `Refresh()` | Refetches queries whose interval is due, or all of them |
| `QueryStatus(statement)` | Reports whether a query is loading or refetching |
| `Problems()` | Returns every problem to report to the model |
| `Snapshot()`, `Restore(state, reads)` | Keeps and restores what the user changed |

## Values

[`Value`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Value) is an OpenUI Lang value; `nil` is null. The concrete types are `Bool`, `Number` (a `float64`, like a JavaScript number), `String`, `List`, `*Map`, `*Element`, `*Plan` and `Binding`.

| Function | Does |
| --- | --- |
| [`ParseJSON`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#ParseJSON) | Reads JSON as a `Value`, keeping object key order |
| [`FromGo`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#FromGo) | Converts Go values: maps get sorted keys, structs go through `encoding/json` |
| [`MarshalJSON`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#MarshalJSON) | Writes a `Value` as `JSON.stringify` would |
| [`Equal`](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#Equal) | Compares two values; object key order is ignored |

A `*Map` keeps JavaScript's own-property order: array indices first, in numeric order, then the other keys in insertion order, so events and state serialize as lang-core's do. The value types also work with `encoding/json`.
