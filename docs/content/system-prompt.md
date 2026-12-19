---
title: System prompt
description: Write the prompt that teaches a model OpenUI Lang and your components, without Node.
sidebar:
  icon: message-square-text
---

`Library.SystemPrompt` writes the system prompt that teaches a model to write OpenUI Lang for your library. It is the Go equivalent of lang-core's `generateSystemPrompt`: the same LibrarySpec and options give the same text, byte for byte. The tests compare it with lang-core's output for 10 option sets.

## Write the prompt

```go
prompt := lib.SystemPrompt(openuilang.PromptOptions{})
```

The default prompt teaches the syntax, lists your components by their signatures and descriptions, and explains hoisting and streaming. It is a pure function of the spec and the options, so build it once at startup and reuse it.

The components come from the LibrarySpec's `components` signatures. A `Library` read from a bare JSON Schema has none, and its prompt lists no components. See [LibrarySpec](/library-spec).

## Offer tools

```go
input, err := openuilang.ParseJSON([]byte(`{
  "type": "object",
  "properties": {"status": {"type": "string", "enum": ["open", "closed"]}},
  "required": ["status"]
}`))
if err != nil {
	log.Fatal(err)
}
prompt := lib.SystemPrompt(openuilang.PromptOptions{
	Tools: []openuilang.Tool{{
		Name:        "listTickets",
		Description: "Tickets with a status",
		InputSchema: input,
	}},
})
```

With tools, the prompt teaches `Query`, `Mutation` and `@Run`, `$variables` and `@Set`, forms, the built-in functions, and lists each tool with its arguments: `listTickets(status: "open" | "closed")`. Read the schemas with `ParseJSON`, which keeps their property order. Tools the prompt offers are only suggestions to the model: the host decides what [runs](/runtime#tools), and a [policy](/checking#set-a-policy) can reject the rest.

## Options

`PromptOptions` mirrors lang-core's `SystemPromptOptions`. The zero value is lang-core's default prompt.

| Field | Effect |
| --- | --- |
| `Tools` | Tools a program may call, in the shape of an MCP tool: name, description, input and output schemas. |
| `ToolNames` | Tools known by name only, listed before `Tools`. |
| `ToolCalls` | Teaches `Query`, `Mutation` and `@Run`. `nil` means on when there are tools. |
| `Bindings` | Teaches `$variables`, `@Set`, `@Reset` and interactive filters. `nil` follows `ToolCalls`. |
| `BuiltinFunctions` | Lists `@Count`, `@Sum` and the other built-ins. `nil` means on when `ToolCalls` or `Bindings` is. |
| `EditMode` | Teaches answering with the changed statements only. See [Editing](/editing). |
| `InlineMode` | Teaches prose with fenced programs. `Parse` and `Stream` read the fenced parts. |
| `Preamble` | Replaces the opening paragraph. |
| `Examples`, `ToolExamples` | Example programs, general ones first. |
| `AdditionalRules` | Appended as `- rule` lines. |

The three switches are `*bool`, so `nil` can mean "follow the others". In Go 1.26, write `new(true)`:

```go
prompt := lib.SystemPrompt(openuilang.PromptOptions{
	Bindings:        new(true),
	AdditionalRules: []string{"Keep every page under ten components."},
})
```

## Send the conversation

Put the prompt in the system message on your server, and keep model keys there too. In history, send only the `Content` of each [stored message](/runtime#store-and-restore-a-page): the OpenUI Lang the model wrote. Decode JSON with `encoding/json`; use `ReadMessage(raw, false)` only for lang-core's marker format.

When a reply had problems, send them in the next request. [`FormatProblems`](/checking#ask-the-model-to-fix-it) phrases them for the model.
