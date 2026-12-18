# Changelog

All notable changes to `github.com/Aniket-508/openui-go` are recorded here.
Releases are prepared by [Knope](https://knope.tech) from the change files in
`.changeset/`.

## 0.2.0 (2026-12-18)

### Breaking Changes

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
