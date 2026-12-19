---
title: Edit a response
description: Let the model answer with only the statements it changed, and merge them into the page.
sidebar:
  label: Editing
  icon: pencil
---

In edit mode the model gets the current program with the request and answers with a patch: only the statements it changed. The host merges the patch by name. A small change costs a few lines of output, and what the user typed stays.

## Turn on edit mode

Teach the model to answer with patches, and send the current program with each request:

```go
prompt := lib.SystemPrompt(openuilang.PromptOptions{EditMode: true})
```

The program you send is the text of the response, without the marker lines of a [stored message](/runtime#store-and-restore-a-page). Without edit mode, every response is a complete program.

## Merge a patch

```go
program := `root = Stack([title, body])
title = Text("Orders")
body = Text("No orders yet")`
patch := "title = Text(\"Your orders\")\nbody = null\nroot = Stack([title])"
fmt.Println(openuilang.Merge(program, patch))
```

```text
root = Stack([title])
title = Text("Your orders")
```

`Merge` follows spec §7, as lang-core's `mergeStatements` does:

- A statement in the patch replaces the one of the same name, in place. A new name is appended.
- `name = null` deletes a statement, state declarations included.
- When the result has a `root`, statements `root` no longer reaches are dropped. `$name` declarations always stay.
- Each statement keeps its source text as written.

The patch may come in markdown fences, with prose around them: only the fenced part is merged. An empty patch leaves the program as it is, and an empty program takes the patch.

## Apply it to the page

Collect the whole patch before you merge. Merging mid-stream would drop statements that a half-written `root` can't reach yet. Then hand the merged program to the same `Runtime`:

```go
// edit merges a finished patch and shows the result. It returns the new
// program, to store and to send with the next request.
func edit(lib *openuilang.Library, page *openuilang.Runtime, current, patch string) string {
	merged := openuilang.Merge(current, patch)
	serve(page, page.SetProgram(openuilang.Parse(merged, lib), false))
	return merged
}
```

The state the user wrote stays: declared defaults can update untouched `$variables`, and deleting a declaration never deletes its value from the store. `SetProgram(..., false)` starts changed queries immediately; handle its effects without calling `EndStream()`. Queries with the same tool and args keep their results.

Say the user clicked **Add** twice on the [counter](/quickstart), and the model sends `label = Text("Guests: " + $count)`. The page shows `Guests: 2`.

## Check before you merge

A patch is model output like any other. To catch a bad edit before the user sees it, [check](/checking) the merged program and send the problems back instead of applying it.
