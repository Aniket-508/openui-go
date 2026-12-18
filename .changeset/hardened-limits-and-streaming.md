---
default: major
---

# Bounded evaluation, faster streaming, and values you can safely modify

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
