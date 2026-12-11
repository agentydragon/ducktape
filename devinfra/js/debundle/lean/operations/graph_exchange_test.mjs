import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures/graph_exchange");

for (const [entry, trace, modules] of [
  ["values.mjs", "values 42 5 12\n", ["right.mjs", "values.mjs"]],
  [
    "consumer.mjs",
    "startup\nvalues 42 5 12\nconsumer 59\n",
    ["consumer.mjs", "right.mjs", "startup.mjs", "values.mjs"],
  ],
]) {
  test(`move right across two initializers using ${entry} as the input`, () => {
    const input = path.join(fixture, entry);
    const out = path.join(process.env.TEST_TMPDIR, entry);
    const verdict = JSON.parse(
      execFileSync(process.env.OPERATIONS, ["--placement-only", input, path.join(fixture, "operations.json"), out])
    );
    assert.deepEqual(verdict.modules.toSorted(), modules);
    const original = observeModule(input);
    assert.deepEqual(original, { exports: { total: 59 }, output: trace });
    assert.deepEqual(observeModule(path.join(out, entry)), original);
    assert.deepEqual(observeModule(path.join(out, "right.mjs")), { exports: { right: 12 }, output: "" });
  });
}
