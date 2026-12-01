import { strict as assert } from "node:assert";
import { summarize } from "./stand_in_summary.mjs";

const source = `import { helper as h, unused } from "./helper.js";
import base from "./base.js";
const table = { h };
let count = 0;
var legacy;
for (var loopVar = 0; loopVar < 1; loopVar++) {}
class Widget extends base {}
function make(a, b = 1, ...rest) { count++; return h(a); }
export function exported(parameter) { return parameter; }
async function load() { return import("./lazy.js"); }
export { table as rows, Widget, make };
export default function render() {}
`;
const summary = summarize(source);
assert.deepEqual(
  summary.imports.map((i) => [i.source.value, i.specifiers.map((s) => s.local.name)]),
  [
    ["./helper.js", ["h", "unused"]],
    ["./base.js", ["base"]],
  ]
);
assert.deepEqual(
  new Set(summary.exports.map(String)),
  new Set(["exported,exported", "rows,table", "Widget,Widget", "make,make", "default,render"])
);
assert.deepEqual(
  new Map(summary.decls),
  new Map([
    ["table", "const"],
    ["count", "let"],
    ["legacy", "var"],
    ["loopVar", "var"],
    ["Widget", "let"],
  ])
);
assert.deepEqual(
  new Set(summary.funs.map((f) => `${f.name}/${f.length}/${f.kind}`)),
  new Set(["make/1/ordinary", "exported/1/ordinary", "load/0/async", "render/0/ordinary"])
);
// Unreferenced imports are not captured.
assert.deepEqual(summary.free, ["base", "h"]);
assert.deepEqual(summary.writtenImports, []);
assert.equal(summary.dependent, true);
assert.deepEqual(summary.dynamicImports, ["./lazy.js"]);
assert.equal(summary.sourceText, source);

assert.deepEqual(summarize(`import { x } from "./x.js"; x = 1;`).writtenImports, ["x"]);
assert.throws(() => summarize("export default 1;"), /anonymous default export/);
assert.deepEqual(summarize("function* g(a) {} async function* h() {}").funs, [
  { name: "g", length: 1, kind: "generator" },
  { name: "h", length: 0, kind: "asyncGenerator" },
]);
assert.throws(() => summarize(`export * from "./x.js";`), /re-export/);
