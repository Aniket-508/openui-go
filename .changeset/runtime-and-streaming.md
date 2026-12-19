---
default: patch
---

# Lower streaming allocations and more predictable tool calls

- `Stream.Push` allocates less when a long list of components fills in, with or without Markdown fences. Earlier snapshots remain safe to read while the next one is built.
- Streamed replies handle late Markdown fences and partial state names without retaining old copies of the whole program.
- Action plans respect the evaluation budget. Replacing or deleting a running mutation discards its late answer and the rest of its action.
- Queries sharing a request refresh once. Query defaults reflect delivered results, and large query graphs take less work to update.
- `Check` reads state like the runtime and handles large tool lists more efficiently. Library functions and actions validate named data types for computed arguments as well as literals.
