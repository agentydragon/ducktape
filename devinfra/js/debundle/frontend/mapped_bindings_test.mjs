import assert from "node:assert/strict";
import { mappedBindings } from "./mapped_bindings.mjs";

const code = `const first = 1, skipped = 2;
export function run() {}
export default class Container {}`;

// Map only the identifiers at generated columns 6, 16 and 21. A lookup
// for "skipped" falls back to "first" and must not claim its source.
const map = { version: 3, names: [], sources: ["input.ts"], mappings: "MAAA;gBACE;qBACA" };
assert.deepEqual(mappedBindings(code, map), [
  { binding: "first", source: "input.ts", line: 1, column: 1 },
  { binding: "run", source: "input.ts", line: 2, column: 3 },
  { binding: "Container", source: "input.ts", line: 3, column: 3 },
]);
