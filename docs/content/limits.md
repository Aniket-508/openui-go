---
title: Limits and concurrency
description: Bounds on untrusted programs, and which types may be shared between goroutines.
sidebar:
  icon: gauge
---

## Untrusted input

Programs are model output, so the package treats them as untrusted. Nothing panics on any input, and an invalid statement is dropped while the rest still renders. A program past a limit is cut off with a `too-deep` or `too-large` [problem](/checking#problems) instead of failing; what is left evaluates to null.

| Limit | Bound |
| --- | --- |
| Expression nesting | 64 levels |
| Parsed program depth, references followed | 200 levels |
| Parsed program size, references followed | 200,000 nodes |
| Evaluation | 1,000,000 steps per call |
| Text built with `+` | 1 MiB. A list joined as text is cut off past it. |
| `ParseJSON` nesting | 256 levels |

lang-core has none of these limits, and no fixture comes near them.

## The step budget

Each call evaluates within one budget, shared by everything it evaluates:

- `Parse`, and each `Stream` chunk: all state defaults together;
- `Check`: those and the tree;
- each `Runtime` call that changes the page or runs an action;
- each `Runtime.Tree`.

An expression node is a step. A built-in costs a step per element of its list, and `@Sort` n log n more. A value handed out as stored, such as a `$name`'s or a query's, costs a step per value in it. Action plans count their steps and captured values. Text costs a step per 64 bytes.

A call that ran out reports it. For a `Runtime`, `Problems` reports it as `too-large` until the next `SetProgram`.

## Concurrency

| Type | Share between goroutines? |
| --- | --- |
| `Library` | Yes. It is immutable and holds its own copy of its spec. |
| `Program` | Yes, also between `Runtime`s. It is never modified after it is returned. |
| `Stream` | No. It holds one response being parsed. |
| `Runtime` | No. It holds the state of one response. |

Make a `Stream` with `NewStream` and a `Runtime` with `NewRuntime`; their zero values are not usable. To parse on one goroutine and draw on another, send `*Program` values between them: see [Parse off the UI goroutine](/streaming#parse-off-the-ui-goroutine).

## Values in and out

A `Runtime` keeps the values you hand it (to `SetState`, `SetField`, `Deliver` and `Restore`, or returned by a `Function`) as they are, so don't modify them afterwards. Everything it hands out (from `Tree`, `State`, `Field`, `Snapshot`, `Actions`, and in effects and events) is a copy you may modify.

A `Program`'s values are shared with the other programs of its stream: read them, don't change them.
