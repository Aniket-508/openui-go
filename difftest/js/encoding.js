// Goja lacks the Encoding Standard's TextEncoder and TextDecoder, which whatwg-url
// creates at load time. This module must be imported before whatwg-url.
import { TextDecoder, TextEncoder } from "@exodus/bytes/encoding.js";

globalThis.TextEncoder ??= TextEncoder;
globalThis.TextDecoder ??= TextDecoder;
