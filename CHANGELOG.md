# Changelog

All notable changes to `github.com/Aniket-508/openui-go` are recorded here.
Releases are prepared by [Knope](https://knope.tech) from the change files in
`.changeset/`.

## 0.3.1 (2026-12-19)

### Fixes

#### Lower streaming allocations and more predictable tool calls

- `Stream.Push` allocates less when a long list of components fills in, with or without Markdown fences. Earlier snapshots remain safe to read while the next one is built.
- Streamed replies handle late Markdown fences and partial state names without retaining old copies of the whole program.
- Action plans respect the evaluation budget. Replacing or deleting a running mutation discards its late answer and the rest of its action.
- Queries sharing a request refresh once. Query defaults reflect delivered results, and large query graphs take less work to update.
- `Check` reads state like the runtime and handles large tool lists more efficiently. Library functions and actions validate named data types for computed arguments as well as literals.

## 0.3.0 (2026-12-18)

### Minor changes

#### Bounded evaluation, faster streaming, and values you can safely modify

- **Evaluation limits hold on any input.** Each `Parse`, `Stream` push,
  `Check`, `Runtime.Tree` and page-changing `Runtime` call shares one budget
  of 1,000,000 steps. Built-ins are charged by the size of their lists,
  `@Sort` by n·log n, and text by its length, with a 1 MiB cap. A program
  past a limit gets a `too-large` problem instead of using unbounded CPU or
  memory.
- **Long streams cost close to their length.** Completed statements are
  prepared, parsed and checked once, so a 2,000-statement reply streamed in
  20-byte chunks takes about a fifth of the time and an eighth of the
  allocations it did.
- **`Stream.End` equals `Parse`,** including when the last statement
  redefines a name and was cut off, and the stream splits statements exactly
  as `Parse` does. A `Push` after `End` starts a new stream.
- **Values handed out are copies.** `Runtime.State`, `Tree`, `Field`,
  `Snapshot`, `Actions`, event params and form state, fetch args and
  `Library.Spec` can be modified without changing the page, the store or
  another `Runtime`. `NewLibrary` copies the spec it is given.
- **Query chains update only what changed.** Answering a query re-evaluates
  only the queries that read it, instead of every query.
- `ParseJSON` sorts index-like keys once, so large objects decode in linear
  time, and `Message` and `*Map` read back with `encoding/json`.

## 0.2.0 (2026-12-18)

### Features

#### `Program.Queries`, `Program.Mutations` and `IsReserved`

`Program.Queries()` and `Program.Mutations()` list the program's Query and
Mutation statements, so a host can tell an `@Run` that changes data, which a
form should validate first, from one that only reloads a query.
`IsReserved(name)` reports the names OpenUI Lang keeps for itself, which a
library should refuse as component names.

## 0.1.0 (2026-12-18)

### Features

#### First release of `openui-lang`

A pure-Go implementation of OpenUI Lang 1.1: parse a whole program or a stream
of chunks, evaluate it, run its state, forms, queries, mutations and actions
as effects for the host, merge edit-mode patches, check a program against a
library, read and write stored messages, and generate the system prompt. It
passes all 59 Level-1 and 12 Level-2 official conformance fixtures and is
differential-tested against `@openuidev/lang-core` 1.3.1.
