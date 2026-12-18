// Differential oracle: the official @openuidev/lang-core computing the canonical
// Level-1 summary of openui-lang/testdata/fixtures/1.0/README.md. Everything below
// mirrors the upstream runner packages/lang-core/src/__tests__/conformance.test.ts
// line for line; only the file I/O and vitest plumbing are replaced by a small API
// that Go calls with strings and gets JSON text back.
import "./globals.js";
import * as z from "zod/v4";
import {
  createLibrary,
  createParser,
  createStore,
  createStreamingParser,
  defineComponent,
  evaluate,
  evaluateRoot,
  jsonToOpenUI,
  markReactive,
  mergeStatements,
  parseStructuredRules,
  validate,
} from "@openuidev/lang-core";
/** Implementations of the library's functions, which a client supplies (README, "The test library"). */
const FUNCTIONS = {
  Upper: ({ text }) => String(text ?? "").toUpperCase(),
};

let spec, schema, library, functions, actionParams;

/** Loads a LibrarySpec. Parsing uses its schema as is; evaluation only needs prop keys,
 *  with the reactive mark on bindable props (signature `$binding<`). */
export function load(libraryJSON) {
  spec = JSON.parse(libraryJSON);
  schema = spec.schema;
  library = {
    ...createLibrary({
      components: Object.entries(spec.components).map(([name, { signature, description }]) => {
        const bindable = new Set([...signature.matchAll(/(\w+)\??: \$binding</g)].map((m) => m[1]));
        const props = Object.keys(schema.$defs[name].properties ?? {}).map((key) => {
          const s = z.any();
          if (bindable.has(key)) markReactive(s);
          return [key, s];
        });
        return defineComponent({ name, description, props: z.object(Object.fromEntries(props)), component: null });
      }),
      root: spec.root,
    }),
    toJSONSchema: () => schema,
  };
  functions = Object.fromEntries(
    Object.entries(schema.functions ?? {}).map(([name, f]) => [name, { ...f, fn: FUNCTIONS[name] }]),
  );
  actionParams = Object.fromEntries(
    Object.entries(schema.actions ?? {}).map(([name, a]) => [name, Object.keys(a.params.properties ?? {})]),
  );
}

const json = (v) => (v === undefined ? v : JSON.parse(JSON.stringify(v)));

// ─── Summary (README, "How the tree is summarized") ───

function summarizeAction(s, ev) {
  // Data posing as a plan ({steps: [null]}, flattened by Action([...])) can hold
  // non-objects; they are no action. The upstream runner would throw here.
  if (s == null || typeof s !== "object") return {};
  switch (s.type) {
    case "continue_conversation":
      return { action: "ToAssistant", args: s.context == null ? [s.message] : [s.message, s.context] };
    case "open_url":
      return { action: "OpenUrl", args: [s.url] };
    case "set":
      return { action: "Set", args: [s.target, ev(s.valueAST) ?? null] };
    case "reset":
      return { action: "Reset", args: s.targets };
    case "run":
      return { action: "Run", args: [s.statementId] };
    default: {
      const params = s.params ?? {};
      const keys = actionParams[s.name] ?? Object.keys(params);
      return { action: s.name, args: keys.map((k) => summarize(params[k], ev)) };
    }
  }
}

function summarize(v, ev) {
  if (v == null || typeof v !== "object") return v ?? null;
  if (Array.isArray(v)) return v.map((x) => summarize(x, ev));
  if (v.type === "element") {
    const props = Object.entries(v.props)
      .map(([k, pv]) => [k, summarize(pv, ev)])
      .filter(([, s]) => s !== null);
    return { type: v.typeName, props: Object.fromEntries(props) };
  }
  if (Array.isArray(v.steps)) return { actions: v.steps.map((s) => summarizeAction(s, ev)) };
  if (v.__reactive === "assign") return { $binding: v.target };
  return Object.fromEntries(Object.entries(v).map(([k, pv]) => [k, summarize(pv, ev)]));
}

/** The canonical result at stream end, plus the evaluated tree for the roundtrip check. */
function evaluateResult(result) {
  const store = createStore();
  store.initialize(result.stateDeclarations ?? {}, {});
  // At stream end no fetch has returned: a query reads its defaults, a mutation is idle.
  const ctx = {
    getState: (name) => store.get(name) ?? null,
    resolveRef: (name) => {
      const q = result.queryStatements.find((s) => s.statementId === name);
      if (q) return q.defaultsAST ? evaluate(q.defaultsAST, ctx) : null;
      const m = result.mutationStatements.some((s) => s.statementId === name);
      return m ? { status: "idle", data: null, error: null } : null;
    },
    functions,
    actions: schema.actions,
  };
  const runtimeErrors = [];
  const tree = evaluateRoot(result, { ctx, library, store, errors: runtimeErrors });
  // The error objects of language.md, section 8.3.
  const errorObjects = [
    ...result.meta.errors.map((e) => ({ source: "parser", ...e, path: e.path || undefined })),
    ...runtimeErrors,
  ];
  return {
    tree,
    summary: {
      root: summarize(tree, (ast) => evaluate(ast, ctx)),
      errors: errorObjects.map(({ code, statementId }) => ({ code, statementId })),
      // Only the structural fields; message and hint are model text and never compared.
      errorObjects: errorObjects.map(({ source, code, statementId, component, path }) =>
        ({ source, code, statementId, component, path })),
      unresolved: result.meta.unresolved,
      orphans: result.meta.orphaned,
      incomplete: result.meta.incomplete,
      state: json(result.stateDeclarations ?? {}),
    },
  };
}

const parse = (text) => createParser(schema, spec.root).parse(text);
const summary = (result, extra) => JSON.stringify({ ...evaluateResult(result).summary, ...extra });

// ─── API (all results are JSON text) ───

/** Batch parse of a whole program. */
export function program(text) {
  return summary(parse(text));
}

/** Pushes each chunk, the last one ending the stream. */
export function stream(chunksJSON) {
  const chunks = JSON.parse(chunksJSON);
  const parser = createStreamingParser(schema, spec.root);
  chunks.forEach((chunk, i) => parser.push(chunk, i === chunks.length - 1));
  return summary(parser.getResult(true));
}

/** The statement names of a merged program: each line starting `name =` at column 0. */
const statementNames = (text) => text.split("\n").flatMap((l) => /^(\$?\w+)\s*=(?!=)/.exec(l)?.[1] ?? []);

/** Merges the patch into the program (language.md, section 7) and summarizes the result. */
export function edit(input, patch) {
  const merged = mergeStatements(input, patch);
  return summary(parse(merged), { statements: statementNames(merged) });
}

export const merge = (existing, patch) => mergeStatements(existing, patch);

/** Serializes the evaluated tree back to OpenUI Lang ("" when there is no tree). */
export function serialize(text) {
  const { tree } = evaluateResult(parse(text));
  return tree ? jsonToOpenUI(tree, library) : "";
}

/** Reports whether the value passes the validation rules (language.md, section 5.4). */
export function valid(rulesJSON, valueJSON) {
  return validate(JSON.parse(valueJSON), parseStructuredRules(JSON.parse(rulesJSON))) === undefined;
}
