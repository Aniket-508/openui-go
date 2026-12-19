// Package openuilang implements OpenUI Lang, the compact, line-oriented
// language a model writes to describe a user interface (spec 1.1). A program
// binds one name per line; the first line, root, gives the page's shape and
// later lines fill it in, so a client can render it while it streams:
//
//	root = Stack([title, Button("Add", @Set($count, $count + 1))])
//	title = Text("Clicked " + $count + " times")
//	$count = 0
//
// The package is the language core without UI or I/O: it parses, streams,
// evaluates and runs programs, merges edit-mode patches, checks programs
// against their library, and writes the system prompt that teaches a model
// the language. Rendering the tree, calling tools and storing messages are
// left to the host. The main entry points:
//
//   - [Library] reads a LibrarySpec: the components, their props as JSON
//     Schemas, and the library's own functions and actions.
//   - [Parse] parses a whole program and [Stream] one arriving in chunks;
//     both give a [Program] with its tree, state defaults and [Problem]s.
//   - [Runtime] evaluates a program against its state and query results,
//     runs button actions, and reports what the host must do as Effects.
//   - [Merge] applies an edit-mode patch to a program.
//   - [Library.SystemPrompt] writes the system prompt.
//   - [Message] stores a response with its context. Use encoding/json for
//     arbitrary UTF-8 text and JSON state; [ReadMessage] and [WriteMessage]
//     implement lang-core's unescaped marker format.
//
// The import path ends in openui-lang, like the Rust crate; a Go name can't
// hold a hyphen, so the package is openuilang:
//
//	import openuilang "github.com/Aniket-508/openui-go/openui-lang"
//
// # Conformance
//
// The package passes all 59 Level-1 and 12 Level-2 cases of the official
// conformance fixtures (testdata/fixtures/1.0), and is differential-tested
// against the official TypeScript implementation, @openuidev/lang-core
// 1.3.1, run in a JavaScript engine. Where lang-core and the spec disagree,
// lang-core's behavior is followed, except where the spec is explicit: a
// component instance reads as an object without fields (spec §3.1).
//
// # Streaming and running
//
// Push each chunk the model streams to a [Stream] and hand the program to a
// [Runtime]; at the end of the stream, end both:
//
//	s := openuilang.NewStream(lib)
//	rt := openuilang.NewRuntime(lib)
//	for chunk := range chunks {
//		handle(rt.SetProgram(s.Push(chunk), true))
//		tree, problems := rt.Tree() // render tree
//	}
//	handle(rt.SetProgram(s.End(), true))
//	handle(rt.EndStream())
//
// [Stream.End] finishes parsing. [Runtime.EndStream] starts queries. For
// a complete program or an edit, use handle(rt.SetProgram(p, false))
// instead: [Runtime.SetProgram] starts queries immediately and returns
// their effects. An extra EndStream is unnecessary and won't replay them.
// Keep action buttons disabled while streaming.
//
// When the user clicks a button, pass the [Plan] its action prop holds to
// [Runtime.Act] and carry out the effects it returns, such as running a
// tool or sending an event to the model. A button that submits a form
// calls [Runtime.Validate] first and acts only when no field fails; which
// buttons submit is the renderer's choice. [Runtime.Actions] tells what a
// plan does without running it.
//
// Filter [Event]s before forwarding them. FormState holds just the named
// form if it has a field map in the store, otherwise the whole store.
// This includes named forms with only bound inputs: [Runtime.SetState]
// writes a variable, not a form entry.
//
// # Untrusted input
//
// Programs are model output and are treated as untrusted. Nothing panics on
// any input, and a program past a limit is cut off with a "too-deep" or
// "too-large" [Problem] instead of failing: what is left evaluates to null.
// The limits:
//
//   - Expressions nest at most 64 levels deep, and a parsed program at most
//     200 levels and 200,000 nodes with references followed.
//   - Each call evaluates within one budget of 1,000,000 steps, shared by
//     everything it evaluates: [Parse] and each [Stream] chunk (all state
//     defaults together), [Check] (those and the tree), each [Runtime] call
//     that changes the page or runs an action, and each [Runtime.Tree]. A
//     call that ran out reports it; for the Runtime, [Runtime.Problems]
//     does. An expression node is a step; a built-in costs a
//     step per element of its list, and @Sort n log n more; a value handed
//     out as stored, such as a $name's or a query's, costs a step per value
//     in it, a list held twice counted twice. Plans count their steps and
//     captured values; text costs a step per 64 bytes.
//   - Text built by + is at most 1 MiB; a list joined as text is cut off
//     past it.
//   - [ParseJSON] rejects JSON nested deeper than 256 levels.
//
// lang-core has none of these limits; no fixture comes near them.
//
// # Concurrency
//
// A [Library] is immutable, holding its own copy of its spec, and may be
// shared by any number of goroutines. A [Program] is not modified after it
// is returned, and may be shared by any number of goroutines and Runtimes:
// what a Runtime hands out are copies. A [Stream] or [Runtime] holds the
// state of one response and is not safe for concurrent use; make each with
// its constructor.
package openuilang
