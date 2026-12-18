// Host globals lang-core expects and Goja lacks. Imported first by oracle.js.
import "./encoding.js";
import { parseURL, serializeURL } from "whatwg-url/lib/url-state-machine.js";

// lang-core only uses the console for diagnostics.
globalThis.console = { log() {}, warn() {}, error() {} };

// lang-core only constructs a URL to test that a string parses (the `url`
// validation rule), so the constructor is all it needs. It runs the URL
// Standard's reference parser, the rules Node's URL follows, on the USVStrings.
globalThis.URL ??= class URL {
  constructor(url, base) {
    let baseURL = null;
    if (base !== undefined) {
      baseURL = parseURL(usv(base));
      if (baseURL === null) throw new TypeError("Invalid base URL");
    }
    const parsed = parseURL(usv(url), { baseURL });
    if (parsed === null) throw new TypeError("Invalid URL");
    this.href = serializeURL(parsed);
  }

  toString() {
    return this.href;
  }
};

// Goja's Array.prototype.sort is Go's sort.Stable and reads a -0 comparator
// result as "less", so it reverses ties of lang-core's descending @Sort
// (which returns -cmp). This one sorts as V8 does: SortCompare (undefined
// last, a comparator result below 0 means less, NaN and -0 are ties) under
// V8's TimSort (third_party/v8/builtins/array-sort.tq). Below 64 elements
// TimSort is one run grown by binary insertion, ported exactly, so even an
// inconsistent comparator (mixed numbers and strings in @Sort) orders as in
// V8; longer arrays merge runs stably, which agrees with V8 for every
// consistent comparator.
Object.defineProperty(Array.prototype, "sort", {
  value: function sort(comparefn) {
    if (comparefn !== undefined && typeof comparefn !== "function") {
      throw new TypeError("The comparison function must be either a function or undefined");
    }
    const obj = Object(this);
    const len = Math.min(Math.max(Math.trunc(Number(obj.length)) || 0, 0), Number.MAX_SAFE_INTEGER);
    const items = [];
    let undefs = 0;
    for (let i = 0; i < len; i++) {
      if (!(i in obj)) continue;
      const v = obj[i];
      if (v === undefined) undefs++;
      else items.push(v);
    }
    const less =
      comparefn === undefined
        ? (x, y) => String(x) < String(y)
        : (x, y) => Number(comparefn(x, y)) < 0;
    timSort(items, less);
    let i = 0;
    for (const v of items) obj[i++] = v;
    for (let j = 0; j < undefs; j++) obj[i++] = undefined;
    for (; i < len; i++) delete obj[i];
    return obj;
  },
  writable: true,
  configurable: true,
});

function timSort(a, less) {
  const n = a.length;
  if (n < 2) return;
  if (n < 64) {
    binaryInsertionSort(a, less, countAndMakeRun(a, less, n), n);
    return;
  }
  mergeSort(a, less, 0, n, a.slice());
}

/** The length of the run at the start: ascending, or strictly descending and then reversed. */
function countAndMakeRun(a, less, n) {
  let run = 2;
  const descending = less(a[1], a[0]);
  while (run < n && less(a[run], a[run - 1]) === descending) run++;
  if (descending) {
    for (let i = 0, j = run - 1; i < j; i++, j--) [a[i], a[j]] = [a[j], a[i]];
  }
  return run;
}

/** Extends the sorted a[0:start] to a[0:n]. */
function binaryInsertionSort(a, less, start, n) {
  for (; start < n; start++) {
    const pivot = a[start];
    let left = 0;
    let right = start;
    while (left < right) {
      const mid = left + ((right - left) >> 1);
      if (less(pivot, a[mid])) right = mid;
      else left = mid + 1;
    }
    for (let i = start; i > left; i--) a[i] = a[i - 1];
    a[left] = pivot;
  }
}

/** A stable top-down merge sort of a[lo:hi], tmp a scratch copy. */
function mergeSort(a, less, lo, hi, tmp) {
  if (hi - lo < 2) return;
  const mid = (lo + hi) >> 1;
  mergeSort(a, less, lo, mid, tmp);
  mergeSort(a, less, mid, hi, tmp);
  for (let i = lo; i < hi; i++) tmp[i] = a[i];
  let i = lo;
  let j = mid;
  for (let k = lo; k < hi; k++) {
    a[k] = j < hi && (i >= mid || less(tmp[j], tmp[i])) ? tmp[j++] : tmp[i++];
  }
}

/** WebIDL USVString conversion: lone surrogates become U+FFFD. */
function usv(v) {
  const s = String(v);
  let out = "";
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c >= 0xd800 && c <= 0xdbff) {
      const d = s.charCodeAt(i + 1);
      if (d >= 0xdc00 && d <= 0xdfff) {
        out += s[i] + s[++i];
        continue;
      }
    }
    out += c >= 0xd800 && c <= 0xdfff ? "\ufffd" : s[i];
  }
  return out;
}
