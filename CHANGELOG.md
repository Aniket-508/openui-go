# Changelog

All notable changes to `github.com/Aniket-508/openui-go` are recorded here.
Releases are prepared by [Knope](https://knope.tech) from the change files in
`.changeset/`.
## 0.0.1 (2026-12-18)

### Features

- openui-lang, OpenUI Lang 1.1 in pure Go

#### First release of `openuilang`

A pure-Go implementation of OpenUI Lang 1.1: parse a whole program or a stream
of chunks, evaluate it, run its state, forms, queries, mutations and actions
as effects for the host, merge edit-mode patches, check a program against a
library, read and write stored messages, and generate the system prompt. It
passes all 59 Level-1 and 12 Level-2 official conformance fixtures and is
differential-tested against `@openuidev/lang-core` 1.3.1.
