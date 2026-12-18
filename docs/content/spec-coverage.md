---
title: Spec coverage
description: Every official conformance fixture passes unmodified, and a differential test compares the package with lang-core.
sidebar:
  icon: list-checks
---

The package implements [OpenUI Lang 1.1](https://github.com/thesysdev/openui/blob/main/spec/language.md). The [conformance test](https://github.com/Aniket-508/openui-go/blob/main/openui-lang/conformance_test.go) runs every fixture from the spec's [`spec/fixtures/1.0`](https://github.com/thesysdev/openui/tree/main/spec/fixtures/1.0), copied unmodified into [`openui-lang/testdata/fixtures/1.0`](https://github.com/Aniket-508/openui-go/tree/main/openui-lang/testdata/fixtures/1.0).

## Fixtures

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

Program fixtures are the spec's level 1: parse, evaluate at the end of the stream, and compare the tree, errors, unresolved names, orphans, state and merged statements. Interaction fixtures are level 2: they click buttons, type into inputs and deliver tool results through a `Runtime`, then compare the events the host received, the tool calls and the state.

The tests go further than the fixtures ask:

- Streaming fixtures run chunk by chunk, and every fixture cut at every byte must equal a whole parse.
- Every parser entry point has a fuzz target, and CI runs each one briefly on every push.
- `Library.SystemPrompt` is compared byte for byte with lang-core's output for 10 option sets.

## Differential testing

The fixtures cover what the spec says. Where it leaves a detail open, the package does what the official TypeScript runtime does, and a second test checks that it does.

[`difftest/`](https://github.com/Aniket-508/openui-go/tree/main/difftest) is a separate module, so users never download its dependencies. It bundles `@openuidev/lang-core` 1.3.1 and runs it in [Goja](https://github.com/dop251/goja), a JavaScript engine written in Go, so the tests need no Node. Both implementations then get the same input, and their results are compared:

- every program fixture, parsed whole, streamed in its chunks, and merged with its patch;
- programs on which the two once disagreed, kept as regressions;
- programs from a structured generator, as a Go fuzz target. It writes components, references, state, ternaries, member access, built-ins, actions, queries, mutations, fences, comments and truncation, splits them into random chunks and merges random patches.

```sh
cd difftest
go test ./...
go test -run '^$' -fuzz '^FuzzDifferential$' -fuzztime 5m
```

## Where it differs from lang-core

Where the spec is explicit and lang-core differs, the package follows the spec. For example, a component instance reads as an object without fields (§3.1), where lang-core exposes its internals, and the state store holds values, not lang-core's internal objects.

Each deliberate difference is listed in [`difftest/divergences_test.go`](https://github.com/Aniket-508/openui-go/blob/main/difftest/divergences_test.go) with its reason, and filtered from the comparison as narrowly as possible: only the values where it shows are rewritten, and everything around them is still compared. A difference that matters to a Go caller is also documented on the symbol it affects.

To report a bug, a short program plus what lang-core does with it is most useful.
