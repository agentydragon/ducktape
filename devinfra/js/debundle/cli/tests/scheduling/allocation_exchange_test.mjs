import assert from "node:assert/strict";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function run(first, second, imports = []) {
  return runSelectorSpec({
    source: `export const a = ${first}; export const b = ${second}; export const same = a === b;`,
    owners: [{ name: "b", bindings: ["b"], imports }],
    expectedExit: imports.length ? 1 : 0,
  });
}

function observe(entry) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(
    consumer,
    `import { a, b, same } from "./entry.mjs";
export const before = [b.length, 0 in b, 1 in b, b[2], same, a === b];
b[0] = 7;
export const changed = [b[0], a[0] === 7];\n`
  );
  return observeModule(consumer);
}

for (const [a, b] of [
  ["[1]", "[,,3]"],
  ["{x:1}", "[,,3]"],
  ["[,,3]", "[,,3]"],
]) {
  test(a + " / " + b, () => {
    const { entry, out, verdict } = run(a, b);
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const original = observe(entry);
    assert.deepEqual(original.exports, { before: [3, false, false, 3, false, false], changed: [7, false] });
    assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
  });
}

test("refuse a sparse literal that reads the allocation it would cross", () => {
  const { out, verdict } = run("[1]", "[,a]", [{ chunk: "main" }]);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
