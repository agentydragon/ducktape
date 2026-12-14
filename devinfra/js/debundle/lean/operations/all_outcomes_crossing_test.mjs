import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

import { certify, refuseExchange } from "./exchange_checks.mjs";

// Move `const moved = "marker"` ahead of one retained unit that completes
// normally. `CoreJS.IndepSwap.Indep.swap` proves all-outcomes for such an
// exchange when both units complete or exhaust their bound and neither reads
// what the other writes. A call is marked `todo`: completing it needs a proof
// about the callee's body, so the exchange still earns only up-to-stop.

function split(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "crossing-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "moved.mjs", units }]));
  return { entry, ops, out };
}

const crossed = [
  ["a primitive initializer", "const retained = 1;", false],
  ["an empty object literal", "const retained = {};", false],
  ["an array literal", "const retained = [1, 2];", false],
  ["an empty class", "class retained {}", false],
  [
    "a class with methods and a literal static field",
    'class retained { static limit = 3; get size() { return 1; } run() { return "run"; } }',
    false,
  ],
  ["a regular expression literal", "const retained = /a/;", false],
  ["a call to a local function", "function make() { return 1; } const retained = make();", true],
];

for (const [name, retained, todo] of crossed) {
  test(`move a string constant ahead of ${name} with all-outcomes`, { todo }, () => {
    const source = `${retained}\nconst moved = "marker";\nexport { moved };\n`;
    const movedUnit = retained.startsWith("function") ? 2 : 1;
    const { entry, ops, out } = split(source, [movedUnit]);
    certify(entry, ops, out);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, observeModule(entry).exports);
  });
}

test("a moved initializer cannot cross a write to a binding it reads", () => {
  const source = "let base = 1;\nbase = 2;\nconst moved = base;\nexport { moved };\n";
  const { entry, ops, out } = split(source, [2]);
  const verdict = refuseExchange(entry, ops, out);
  assert.match(verdict.reason, /cannot exchange units 1 and 2\b/);
});
