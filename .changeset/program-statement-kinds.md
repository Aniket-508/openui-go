---
default: major
---

# `Program.Queries`, `Program.Mutations` and `IsReserved`

`Program.Queries()` and `Program.Mutations()` list the program's Query and
Mutation statements, so a host can tell an `@Run` that changes data, which a
form should validate first, from one that only reloads a query.
`IsReserved(name)` reports the names OpenUI Lang keeps for itself, which a
library should refuse as component names.
