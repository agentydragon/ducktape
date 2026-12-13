import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { refuseStagedSchedule } from "./check_move.mjs";
import { certify } from "./exchange_checks.mjs";

const fixture = path.join(import.meta.dirname, "fixtures/graph_exchange");

for (const [entry, trace, modules] of [
  ["values.mjs", ["values", 42, 5, 12], ["right.mjs", "trace.mjs", "values.mjs"]],
  [
    "consumer.mjs",
    ["startup", "values", 42, 5, 12, "consumer", 59],
    ["consumer.mjs", "right.mjs", "startup.mjs", "trace.mjs", "values.mjs"],
  ],
]) {
  test(`move right across two initializers using ${entry} as the input`, () => {
    const input = path.join(fixture, entry);
    const out = path.join(process.env.TEST_TMPDIR, entry);
    const verdict = certify(input, path.join(fixture, "operations.json"), out);
    assert.deepEqual(verdict.modules.toSorted(), modules);
    const original = observeModule(input);
    assert.deepEqual(original, { exports: { total: 59, trace }, output: "" });
    assert.deepEqual(observeModule(path.join(out, entry)), original);
    assert.deepEqual(observeModule(path.join(out, "right.mjs")), { exports: { right: 12 }, output: "" });
  });
}

test("refuse to move right ahead of the initializer it reads", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "dependent-"));
  for (const name of ["consumer.mjs", "startup.mjs", "trace.mjs"])
    copyFileSync(path.join(fixture, name), path.join(dir, name));
  const recipe = path.join(dir, "operations.json");
  writeFileSync(
    recipe,
    JSON.stringify([{ source: "values.mjs", target: "right.mjs", units: [3], importOrder: ["values.mjs"] }])
  );
  const values = path.join(dir, "values.mjs");
  const entry = path.join(dir, "consumer.mjs");
  const middle = "const middle = 2 + 3;";
  const right = "const right = middle + 7;";
  const provider = (first, second) => `import { trace } from "./trace.mjs";
    const left = 6 * 7;
    ${first}
    ${second}
    export const total = left + middle + right;
    export { trace };`;
  writeFileSync(values, provider(middle, right));
  refuseStagedSchedule([entry, recipe, path.join(dir, "out")], "structural_non_local_allocation");
  assert.deepEqual(observeModule(entry), { output: "", exports: { total: 59, trace: ["startup", "consumer", 59] } });
  writeFileSync(values, provider(right, middle));
  assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
});
