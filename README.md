# openui-go

[![Go Reference](https://pkg.go.dev/badge/github.com/Aniket-508/openui-go/openui-lang.svg)](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang)
[![CI](https://github.com/Aniket-508/openui-go/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Aniket-508/openui-go/actions/workflows/ci.yml)
[![Conformance](https://img.shields.io/badge/OpenUI_Lang_1.0-59%2F59_%2B_12%2F12-2ea44f)](#conformance)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

[OpenUI Lang](https://www.openui.com/docs/openui-lang/syntax) in Go. OpenUI Lang is the compact language a model writes to describe an interface instead of answering with text. Package `openuilang` reads it, checks it and runs it, with no UI, no I/O and no dependencies outside the standard library, so a desktop app, a terminal, a game or a Go server can draw or validate what a model wrote.

It implements the same behaviour as the official TypeScript runtime, [`@openuidev/lang-core`](https://github.com/thesysdev/openui/tree/main/packages/lang-core), and is tested against it.

This is an unofficial implementation and is not affiliated with Thesys, the authors of OpenUI.

```sh
go get github.com/Aniket-508/openui-go/openui-lang
```

The import path ends in `openui-lang`, like the Rust crate. Go identifiers can't contain a hyphen, so the package itself is named `openuilang`, the way the Rust crate is used as `openui_lang`. Write the name in the import so `goimports` doesn't have to guess it:

```go
import openuilang "github.com/Aniket-508/openui-go/openui-lang"
```

## What it does

- **Parses** a whole program, or one arriving in chunks. Every chunk gives a valid tree, and the end result equals a whole parse (spec §4).
- **Runs** a page: state, two-way bindings, forms and their validation rules, queries, mutations and actions. The runtime never calls a tool or opens a URL itself. It returns effects, and your app carries them out.
- **Merges** edit-mode patches, where the model sends only the statements it changed.
- **Checks** a program against your component library and a policy (no mutations, only these tools), with problems phrased for the model to fix.
- **Writes the system prompt** for your library, byte for byte what `generateSystemPrompt` writes.
- **Treats model output as untrusted**: nothing panics on any input, and nesting, size and evaluation steps are bounded.

## Example

```go
lib, err := openuilang.ParseLibrary(librarySpecJSON) // your components, as a LibrarySpec
if err != nil {
	return err
}

stream := openuilang.NewStream(lib)
page := openuilang.NewRuntime(lib)

// As the model's reply arrives:
for chunk := range reply {
	page.SetProgram(stream.Push(chunk), true)
	tree, _ := page.Tree() // draw tree
}

// When the reply ends, queries run. Carry out what the runtime asks for:
page.SetProgram(stream.End(), false)
for _, effect := range page.EndStream() {
	switch e := effect.(type) {
	case openuilang.FetchEffect:
		result, err := callTool(e.Tool, e.Args)
		handle(page.Deliver(e.ID, result, err, time.Now()))
	case openuilang.EventEffect:
		sendToModel(e.Event) // @ToAssistant, @OpenUrl, form submissions
	}
}

// When the user clicks a button, run the plan its action prop holds. A submit
// button checks its form first and stops on the first failing field:
if failed := page.Validate("signup"); len(failed) > 0 {
	focus(failed[0]) // page.FieldError("signup", failed[0]) tells why
} else {
	handle(page.Act("Save", "signup", button.Prop("action").(*openuilang.Plan)))
}
```

Runnable examples for parsing, streaming, merging, the runtime and the system prompt are on [pkg.go.dev](https://pkg.go.dev/github.com/Aniket-508/openui-go/openui-lang#pkg-examples).

| Type or function | Use it to |
| --- | --- |
| `ParseLibrary`, `Library` | Read a LibrarySpec: components, prop schemas, functions and actions |
| `Parse`, `Stream`, `Program` | Parse a whole program or a stream of chunks |
| `Runtime`, `Effect`, `Event` | Evaluate the tree with state and query results, run actions |
| `Merge` | Apply an edit-mode patch |
| `Check`, `Policy`, `FormatProblems` | Validate a program and report problems back to the model |
| `Library.SystemPrompt` | Generate the system prompt |
| `ReadMessage`, `WriteMessage` | Store and restore a response with its state |

## Conformance

| | |
| --- | --- |
| Language | OpenUI Lang 1.1 ([spec/language.md](https://github.com/thesysdev/openui/blob/main/spec/language.md)) |
| Official fixtures | `spec/fixtures/1.0`, copied unchanged into [`openui-lang/testdata/fixtures/1.0`](openui-lang/testdata/fixtures/1.0) |
| Program cases (level 1) | 59 of 59. Streaming cases pass both chunk by chunk and as one parse, and every fixture cut at every byte still equals a whole parse. |
| Interaction cases (level 2) | 12 of 12: clicks, typing and tool results replayed through `Runtime` |
| Differential tests | [`difftest/`](difftest) runs the official `@openuidev/lang-core` 1.3.1 in [Goja](https://github.com/dop251/goja) and compares it with this package on every fixture and on generated programs. Deliberate differences are listed there with the reason. |
| System prompt | Compared byte for byte with lang-core's output for 11 option sets |

Where the spec is explicit and lang-core differs, the package follows the spec: for example, a component instance reads as an object without fields (§3.1). Every such difference is documented on the symbol it affects.

## Limits

Programs come from a model, so they are bounded: expressions nest at most 64 levels, a parsed program at most 200 levels and 200,000 nodes, and evaluation takes at most 1,000,000 steps. Past a limit the program is cut off with a `too-deep` or `too-large` problem instead of failing. A `Library` is immutable and safe to share; a `Stream` or `Runtime` holds one response and is not safe for concurrent use.

## Renderers

- [openui-mygo](https://github.com/Aniket-508/openui-mygo) draws OpenUI Lang with native [MyGo](https://github.com/egoist/mygo) widgets.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Changes are released with [Knope](https://knope.tech) from change files, and every release is a `vX.Y.Z` tag that the Go proxy serves.

## License

[MIT](LICENSE). The conformance fixtures and the behaviour this package reproduces come from [OpenUI](https://github.com/thesysdev/openui) (MIT, © Thesys Inc.), and the design follows the Rust [openui-lang](https://github.com/wenod/openui-lang) crate (MIT); see [NOTICE](NOTICE).
