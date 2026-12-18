---
title: LibrarySpec
description: The JSON that lists your components, and why its property order is the positional ABI.
sidebar:
  icon: library
---

A LibrarySpec is one JSON document that describes a component library: each component's props as a JSON Schema, a signature and description for the prompt, and the library's own functions and actions. The parser, the runtime, `Check` and `SystemPrompt` all read it. It drives parsing, validation and the prompt, not rendering: how a component looks is up to your renderer.

## Read a spec

```go
lib, err := openuilang.ParseLibrary(data)
if err != nil {
	log.Fatal(err)
}
fmt.Println(lib.ID(), lib.Version(), lib.Root(), lib.ComponentNames())
```

With the [quickstart](/quickstart)'s `library.json`, this prints `demo 1.0.0 Stack [Stack Text Button]`.

A `Library` is immutable and safe to share between goroutines, so read it once at startup. It keeps its own copy of the spec; `Spec` returns another. `ParseLibrary` fails when `root` names no component, or when a function or action reuses the name of a built-in, a component or another call.

To build a spec in Go, use `ParseJSON` and `NewLibrary`. Don't build it from a Go map: maps have no order, and `FromGo` sorts their keys.

## Where specs come from

With the TypeScript library, `library.toSpec()` returns a LibrarySpec, and `npx @openuidev/cli generate --spec` prints one. You can also write one by hand, as the quickstart does. `toJSONSchema()` returns the `schema` alone. `ParseLibrary` reads that too, but it has no signatures, so the [system prompt](/system-prompt) lists no components.

| Field | Meaning |
| --- | --- |
| `id`, `version` | Metadata, such as `support` and `1.2.0`. Used in a stored message's `library=` attribute. |
| `root` | The root component. Without it, only a statement named `root` is an entry. |
| `schema` | The validation schema. `properties` names the components, `$defs` holds one entry per component and per action a prop refers to, and `functions` and `actions` hold the params of the library's own calls. |
| `components` | Per component, a `signature` and a `description` for the prompt. |

The format is [prompt.md §2](https://github.com/thesysdev/openui/blob/main/spec/prompt.md#2-the-libraryspec).

## Property order is the ABI

A model writes arguments by position, not by name. The key order of a component's `properties` in `$defs` is its positional order:

```json
"Button": {
  "type": "object",
  "properties": {
    "label": {"type": "string"},
    "action": {"$ref": "#/$defs/ActionExpression"},
    "variant": {"type": "string", "enum": ["primary", "secondary"]}
  },
  "required": ["label"]
}
```

`Button("Save", @ToAssistant("Saved"), "primary")` sets `label`, `action` and `variant`, in that order. Optional arguments are left out from the end. Extra ones are dropped with an `excess-args` problem. `Element.Props` keeps this order too.

Stored programs are plain text, so the order is a contract with every reply already written. To keep them readable (prompt.md §3.2):

1. Only add props at the end. Never reorder or remove one.
2. Give a new required prop a `default`. Old programs can't supply it, and the default fills it. With a default, it counts as optional, so it goes at the end.
3. Put required props before optional ones.

This is why the package reads JSON with `ParseJSON`, which keeps key order, wherever order matters: specs, tool schemas and tool results.

## Bindings, slots and actions

- **Bindable props.** The schema has no marker for them. A prop is bindable when its signature prints `$binding<…>`, as in `Input(name: string, value?: $binding<string>)`. A model can then pass a `$variable`, and the tree holds a `Binding`.
- **Component slots.** A prop that takes a component is a `$ref` to its `$defs` entry, or an `anyOf` of them. A list of components puts that in `items`.
- **Actions.** An action prop is `{"$ref": "#/$defs/ActionExpression"}` and takes any action. An `anyOf` of `$ref`s to action names, such as `#/$defs/OpenUrl`, takes only those.

## Functions and actions

`schema.functions` and `schema.actions` declare the library's own calls, each with a `params` object whose key order is, again, the positional order:

```json
"functions": {
  "Upper": {
    "description": "The text in upper case",
    "params": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]},
    "returns": {"type": "string"}
  }
},
"actions": {
  "CopyToClipboard": {
    "description": "Copies text to the clipboard",
    "params": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"]}
  }
}
```

A program calls them as `@Upper(name)` and `@CopyToClipboard(link)`. Functions are pure and synchronous; register their Go implementations in [`Runtime.Functions`](/runtime#library-functions). Actions never run in the runtime: a click hands the host an `Event` whose `Type` is the action's name and whose `Params` hold its arguments.

## Reserved names

The built-in functions and actions, `Action`, `Query` and `Mutation` mean something on their own. `IsReserved` reports them, so refuse such a component name before it reaches a spec:

```go
for _, name := range []string{"Card", "Query", "Count"} {
	fmt.Println(name, openuilang.IsReserved(name))
}
```

```text
Card false
Query true
Count true
```
