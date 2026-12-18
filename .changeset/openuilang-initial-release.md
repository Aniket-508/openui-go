---
default: minor
---

# First release of `openuilang`

A pure-Go implementation of OpenUI Lang 1.1: parse a whole program or a stream
of chunks, evaluate it, run its state, forms, queries, mutations and actions
as effects for the host, merge edit-mode patches, check a program against a
library, read and write stored messages, and generate the system prompt. It
passes all 59 Level-1 and 12 Level-2 official conformance fixtures and is
differential-tested against `@openuidev/lang-core` 1.3.1.
