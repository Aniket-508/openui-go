<h1 align="center">openui-go</h1>

<p align="center">
  <b><a href="https://www.openui.com/docs/openui-lang/syntax">OpenUI Lang</a> in pure Go.</b><br>
  Parse, stream, run, check and prompt the language models write interfaces in, with no JavaScript runtime and no dependencies.
</p>

<p align="center">
  <a href="https://github.com/Aniket-508/openui-go/actions/workflows/ci.yml"><img src="https://github.com/Aniket-508/openui-go/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Aniket-508/openui-go/releases/latest"><img src="https://img.shields.io/github/v/release/Aniket-508/openui-go?color=00add8&label=release" alt="Latest release"></a>
  <a href="https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang"><img src="https://pkg.go.dev/badge/github.com/Aniket-508/openui-go/openui-lang.svg" alt="Go Reference"></a>
  <a href="#spec-coverage"><img src="https://img.shields.io/badge/OpenUI_Lang_1.0-59%2F59_%2B_12%2F12_fixtures-2ea44f" alt="OpenUI Lang conformance: 59 of 59 program fixtures and 12 of 12 interaction fixtures"></a>
  <img src="https://img.shields.io/badge/go-1.26%2B-00add8?logo=go&logoColor=white" alt="Go 1.26+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="License: MIT"></a>
</p>

<p align="center">
  <a href="https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang"><b>API reference</b></a> ·
  <a href="https://openui-go.vercel.app/">Docs</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#spec-coverage">Spec coverage</a> ·
  <a href="https://github.com/Aniket-508/openui-mygo">Native renderer</a>
</p>

---

OpenUI Lang is the compact language a model writes to describe an interface instead of answering with text. The official runtime, [`@openuidev/lang-core`](https://github.com/thesysdev/openui/tree/main/packages/lang-core), is TypeScript. This module is the same runtime in Go, so a desktop app, a terminal UI, a game or a Go server can draw, run or validate what a model wrote.

It is the Go counterpart of the Rust [`openui-lang`](https://github.com/wenod/openui-lang) crate: the language core with no UI. Renderers such as [openui-mygo](https://github.com/Aniket-508/openui-mygo) build on it.

## Why openui-go

- ✅ **Spec complete.** Implements OpenUI Lang 1.1 and passes all 59 official program fixtures and all 12 interaction fixtures, unmodified.
- 🔬 **Tested against the original.** A differential test runs the official lang-core in a JavaScript engine next to this package, on every fixture and on generated programs, and compares the results.
- ⚡ **Streams for real.** The parser reuses completed statements. Every chunk gives a valid tree, and the final tree equals a whole parse, whatever the chunk boundaries.
- 🧭 **No I/O, no UI.** The runtime never calls a tool, opens a URL or talks to the model. It returns effects and your app carries them out, so authorization stays with the host.
- 🧾 **Prompt included.** `Library.SystemPrompt` writes, byte for byte, the system prompt lang-core's `generateSystemPrompt` writes, without Node.
- 🛡️ **Safe on untrusted output.** Nothing panics on any input, and nesting, size and evaluation steps are bounded. Invalid statements are dropped while the rest still renders.
- 📦 **Standard library only.** No dependencies, no cgo.

## Install

```sh
go get github.com/Aniket-508/openui-go/openui-lang
```

The import path ends in `openui-lang`, like the Rust crate. A Go name can't hold a hyphen, so the package is `openuilang`, the way the Rust crate is used as `openui_lang`. Name it in the import so `goimports` doesn't have to guess:

```go
import openuilang "github.com/Aniket-508/openui-go/openui-lang"
```

## Quick start

```go
package main

import (
	"fmt"
	"log"
	"os"

	openuilang "github.com/Aniket-508/openui-go/openui-lang"
)

func main() {
	// A LibrarySpec lists your components; its property order is the
	// positional order the model writes arguments in.
	spec, err := os.ReadFile("library.json")
	if err != nil {
		log.Fatal(err)
	}
	lib, err := openuilang.ParseLibrary(spec)
	if err != nil {
		log.Fatal(err)
	}

	stream := openuilang.NewStream(lib)
	page := openuilang.NewRuntime(lib)

	// This counter only redraws. Print each change once.
	var last string
	serve := func(effects []openuilang.Effect) {
		for _, effect := range effects {
			if _, ok := effect.(openuilang.RedrawEffect); !ok {
				log.Fatalf("unexpected effect: %T", effect)
			}
			tree, _ := page.Tree()
			if text := string(openuilang.MarshalJSON(tree)); text != last {
				fmt.Println(text)
				last = text
			}
		}
	}

	// Feed the model's reply as it arrives. Each chunk gives a valid tree.
	for _, chunk := range []string{
		"root = Stack([label, add])\n$count = 0\n",
		`label = Text("Clicked " + $count + " times")` + "\n",
		`add = Button("Add", @Set($count, $count + 1))`,
	} {
		serve(page.SetProgram(stream.Push(chunk), true))
	}

	// Install the final parse before letting queries start.
	serve(page.SetProgram(stream.End(), true))
	serve(page.EndStream())

	// A click runs the plan the button's action prop holds.
	tree, _ := page.Tree()
	add := tree.Prop("children").(openuilang.List)[1].(*openuilang.Element)
	serve(page.Act("Add", "", add.Prop("action").(*openuilang.Plan)))
}
```

With the three-component `library.json` from the [package examples](openui-lang/example_test.go), it prints:

```text
{"type":"Stack","props":{"children":[]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 0 times"}}]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 0 times"}},{"type":"Button","props":{"label":"Add","action":{"steps":1}}}]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 1 times"}},{"type":"Button","props":{"label":"Add","action":{"steps":1}}}]}}
```

A reference to a statement that hasn't arrived yet renders nothing until it does, which is why the first tree is empty.

For a streamed reply, keep `streaming` set to `true` through `stream.End()`. The parser is done, but the runtime waits for `page.EndStream()` to start queries. For a whole program or a completed edit, use `serve(page.SetProgram(p, false))` instead: **that call starts queries immediately**. Handle its effects; a later `EndStream()` isn't needed and won't replay a missed fetch.

### Carry out effects

Every call that changes the page returns the effects the host must carry out:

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
			case openuilang.EventEffect: // @ToAssistant, @OpenUrl, custom actions
				e.FormState = nil // don't forward page state by default
				send(e.Event)
			case openuilang.RedrawEffect:
				redraw() // page.Tree() changed
			}
		}
		effects = next
	}
}

// submit runs a form's submit button: validate first, then act.
func submit(page *openuilang.Runtime, form, label string, plan *openuilang.Plan) {
	if failed := page.Validate(form); len(failed) > 0 {
		focus(failed[0]) // page.FieldError(form, failed[0]) says why
		return
	}
	serve(page, page.Act(label, form, plan))
}
```

`callTool`, `wakeAt`, `send`, `redraw` and `focus` are your app's. Runnable examples are on [pkg.go.dev](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#pkg-examples).

**Filter events before forwarding them.** A form name is not a privacy boundary. `Event.FormState` contains just the named form when it has a field map in the store. Otherwise it contains the **whole store**, even for a named form with only bound inputs: `SetState` writes `$variables`, not form fields. Send only the fields and parameters the recipient should see.

### Store a response

For arbitrary UTF-8 model output and JSON state, use `encoding/json` to marshal and unmarshal a `Message` directly. See [store and restore a page](docs/content/runtime.md#store-and-restore-a-page). `WriteMessage` and `ReadMessage` implement lang-core's marker format for interoperability. It doesn't escape markers: even `]]>openui:content?` inside a string can start a new section, and a string context like `"null"` reads back as null.

## API at a glance

| Type or function | Use it to |
| --- | --- |
| `ParseLibrary`, `NewLibrary`, `Library` | Read a LibrarySpec: components, prop schemas, functions and actions |
| `Parse`, `NewStream`, `Program` | Parse a whole program or a stream of chunks; list its statements, queries and mutations |
| `NewRuntime`, `Runtime`, `Effect`, `Event` | Evaluate the tree with state and query results, validate forms, run actions |
| `Runtime.Snapshot`, `Runtime.Restore`, `Message` | Store a response with its state and bring it back |
| `ReadMessage`, `WriteMessage` | Exchange messages in lang-core's marker format |
| `Merge` | Apply an edit-mode patch, where the model sends only the statements it changed |
| `Check`, `Policy`, `FormatProblems` | Validate a program against a library and a policy (no mutations, only these tools), with problems phrased for the model to fix |
| `Library.SystemPrompt`, `PromptOptions` | Write the system prompt |
| `IsReserved` | Refuse component names the language keeps for itself |

## How it works

```mermaid
flowchart LR
  model[Model deltas] --> stream[Stream.Push<br/>completed statements cached]
  stream --> program[Program<br/>tree, state defaults, problems]
  program --> runtime[Runtime<br/>state, forms, queries, actions]
  runtime --> tree[Tree<br/>evaluated elements]
  tree --> renderer[Your renderer]
  renderer -->|typing, clicks| runtime
  runtime -->|effects: fetch, event, wake, redraw| host[Your host]
  host -->|tool results, ticks| runtime
```

- **Incremental.** `Stream` normally reuses completed statements and reparses the unfinished tail, closing open strings and brackets to read it. Long unfinished statements and Markdown fences can make many small pushes much more expensive than one parse.
- **Spec-timed.** Keep action buttons disabled while streaming. Queries start when the runtime leaves streaming mode; mutations need `@Run`. A stale query result is dropped, a failed mutation stops the rest of its action, and `@Set` reads the state at the moment it runs.
- **Effects, not side effects.** Fetches, events, wake-ups and redraws come back as values. The host decides which tools may run and where events go.

## Spec coverage

The [conformance test](openui-lang/conformance_test.go) runs every unmodified fixture from [`spec/fixtures/1.0`](https://github.com/thesysdev/openui/tree/main/spec/fixtures/1.0), copied into [`openui-lang/testdata/fixtures/1.0`](openui-lang/testdata/fixtures/1.0). Streaming fixtures also run chunk by chunk, every fixture cut at every byte still equals a whole parse, and the interaction fixtures click, type and deliver tool results through `Runtime`.

| Area ([language.md](https://github.com/thesysdev/openui/blob/main/spec/language.md)) | Program fixtures | Interaction fixtures | Result |
| --- | :---: | :---: | --- |
| Grammar (§1) | 7 | | ✅ |
| Entry and references (§2) | 7 | | ✅ |
| Evaluation and built-ins (§3) | 9 | | ✅ |
| Streaming (§4) | 4 | | ✅ |
| State, forms and validation (§5) | 5 | 3 | ✅ |
| Queries, mutations and actions (§6) | 10 | 9 | ✅ including chained queries and `query-cycle` |
| Incremental editing (§7) | 5 | | ✅ |
| Errors and recovery (§8) | 12 | | ✅ |
| **Total** | **59** | **12** | **59 / 59 and 12 / 12** |

The system prompt is compared byte for byte with lang-core's output for 10 option sets.

<details>
<summary><b>Differential testing against lang-core</b></summary>

<br>

[`difftest/`](difftest) is a separate module, so users never download its dependencies. It runs the official `@openuidev/lang-core` 1.3.1 in [Goja](https://github.com/dop251/goja), a JavaScript engine written in Go, and compares it with this package:

- on every fixture, batch and streamed;
- on programs from a structured generator (components, references, state, ternaries, member access, built-ins, actions, queries, mutations, fences, comments, truncation) with random chunk splits, as a Go fuzz target;
- through `Merge`.

Where the spec is explicit and lang-core differs, this package follows the spec. For example, a component instance reads as an object without fields (§3.1), where lang-core exposes its internals. Each deliberate difference is listed in [`difftest/divergences_test.go`](difftest/divergences_test.go) with its reason, and filtered as narrowly as possible.

</details>

<details>
<summary><b>Limits and concurrency</b></summary>

<br>

Programs come from a model, so they are bounded. Expressions nest at most 64 levels, a parsed program at most 200 levels and 200,000 nodes, and evaluation takes at most 1,000,000 steps. Past a limit the program is cut off with a `too-deep` or `too-large` problem instead of failing.

A `Library` is immutable and safe to share between goroutines. A `Stream` or `Runtime` holds one response and is not safe for concurrent use.

</details>

## Renderers

| Renderer | Toolkit |
| --- | --- |
| [openui-mygo](https://github.com/Aniket-508/openui-mygo) | Native [MyGo](https://github.com/egoist/mygo) widgets: the 42 official components, custom components, streaming with preserved focus and typed text |

Building a renderer on openui-go? Open a pull request to list it.

<details>
<summary><b>Contributing and releases</b></summary>

<br>

```sh
go test -race ./...
golangci-lint run ./...
(cd difftest && go test ./...)
```

CI runs the tests on Linux, macOS and Windows with the oldest supported and the latest Go, lint and govulncheck, the differential tests and short fuzz runs, and a build of the package from an outside module. Releases are prepared by [Knope](https://knope.tech) from change files; merging the release pull request tags `vX.Y.Z`, which the Go proxy serves. See [CONTRIBUTING.md](CONTRIBUTING.md).

</details>

## License

[MIT](LICENSE). The conformance fixtures and the behaviour this package reproduces come from [OpenUI](https://github.com/thesysdev/openui) (MIT, © Thesys Inc.), and the design follows the Rust [openui-lang](https://github.com/wenod/openui-lang) crate (MIT); see [NOTICE](NOTICE). This is an unofficial implementation, not affiliated with Thesys.
