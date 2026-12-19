---
title: Stream a response
description: Feed a reply to a Stream as it arrives and draw every partial program.
sidebar:
  label: Streaming
  icon: radio
---

## Stream a reply

```go
func stream(lib *openuilang.Library, page *openuilang.Runtime, deltas []string) {
	s := openuilang.NewStream(lib)
	for _, delta := range deltas {
		serve(page, page.SetProgram(s.Push(delta), true))
	}
	serve(page, page.SetProgram(s.End(), true))
	serve(page, page.EndStream())
}
```

`Push` adds a chunk and returns the program so far. Chunks can split statements anywhere, even inside a string. Push only the new decoded text, not JSON envelopes or the whole reply so far. `Text` returns what has arrived.

`s.End()` finishes the **parse**. Install that last program with `streaming` still `true`, then call `page.EndStream()` to let the **runtime** start queries. Pass each call's effects to [the host](/runtime#carry-out-effects).

For a complete program or a finished edit, use `serve(page, page.SetProgram(p, false))` instead. This starts queries immediately. Don't discard those effects: calling `EndStream()` afterwards won't repeat a fetch that's already in flight.

The final program equals what `Parse` gives for the full text, whatever the chunk boundaries. The tests check this for every fixture cut at every byte.

## What shows mid-stream

Prompt the model to write `root` first and refer to content by name. A reference to a statement that hasn't arrived is left out of its list, so the page grows in place:

```go
s := openuilang.NewStream(lib)
for _, chunk := range []string{"root = Stack([ti", "tle])\ntitle = Text(\"Hel", "lo\")\n"} {
	p := s.Push(chunk)
	fmt.Println(string(openuilang.MarshalJSON(p.Root)), p.Incomplete)
}
p := s.End()
fmt.Println(string(openuilang.MarshalJSON(p.Root)), p.Incomplete)
```

```text
{"type":"Stack","props":{"children":[]}} true
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hel"}}]}} true
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hello"}}]}} false
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hello"}}]}} false
```

`Program.Incomplete` reports text that ended inside a string or a bracket. `Element.Partial` marks an element read from such text: its props may still change. A `$name` at the very end of the text may still grow, so it declares no state until more text arrives.

| | While streaming | After `EndStream` |
| --- | --- | --- |
| Program | `SetProgram(p, true)` for each chunk and the final parse | No further `SetProgram` needed |
| `$variables` | Declared as they arrive | Kept, with what the user typed |
| Queries | Not run. On the first stream they read null | Run, showing their defaults until they answer |
| Mutations | Not run | Idle until `@Run` |
| `Runtime.Problems` | Empty | Every problem |

`Runtime.Act` doesn't check the phase. Keep controls that run tools or send events disabled until the stream ends.

## Keep widget state across chunks

`Runtime.Tree` returns a new tree on every call: it shares nothing with earlier trees. Match elements to widgets by `Element.Statement`, the statement each was written as, so focus and typed text survive the next chunk. Inline components have an empty `Statement`.

## Keep updates responsive

`Stream` normally reuses completed statements. Each `Push` reparses the unfinished tail, closing open strings and brackets to read it. A long statement that arrives a few bytes at a time can take quadratic work across the stream. Markdown fences can also force the parser to revisit earlier text when the selected program changes.

Group small deltas before `Push` to reduce repeated work. `Tree` evaluates the whole page, so redraw at most once per frame, not once per token.

## Parse off the UI goroutine

A `Program` is never modified after it is returned and may be shared between goroutines. A `Stream` or `Runtime` holds one response and is not safe for concurrent use. So one goroutine can read the network and parse, and the goroutine that owns the `Runtime` draws:

```go
// read runs next to the network client and parses each delta.
func read(lib *openuilang.Library, deltas <-chan string, programs chan<- *openuilang.Program) {
	s := openuilang.NewStream(lib)
	for delta := range deltas {
		programs <- s.Push(delta)
	}
	programs <- s.End()
	close(programs)
}

// show runs on the UI goroutine, which owns page.
func show(page *openuilang.Runtime, programs <-chan *openuilang.Program) {
	for p := range programs {
		serve(page, page.SetProgram(p, true))
	}
	serve(page, page.EndStream())
}
```

## Start the next reply

After `End`, the next `Push` starts a new stream, and `Reset` empties a stream at any time. Give each new reply its own `Runtime`. Calling `SetProgram` again on the same `Runtime` is for a new version of the same response, such as an [edit](/editing): declared defaults can update untouched state, but what the user wrote stays.

To keep a response with its state, or to show one again later, see [stored messages](/runtime#store-and-restore-a-page).
