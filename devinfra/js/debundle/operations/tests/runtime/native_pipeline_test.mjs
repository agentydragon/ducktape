import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

for (const [fixture, flags, mode, output] of [
  ["full_dependency", [], "certified-startup", ""],
  ["stand_in", ["--placement-only"], "placement-only", "total 18\n"],
]) {
  test(`preserve the ${fixture} provider verbatim in ${mode} mode`, () => {
    const input = path.join(import.meta.dirname, "../../fixtures", fixture);
    const entry = path.join(input, "entry.mjs");
    const out = path.join(process.env.TEST_TMPDIR, fixture);
    const args = [...flags, entry, path.join(input, "operations.json"), out];
    const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.mode, mode);
    assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
    assert.deepEqual(readFileSync(path.join(out, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
    const original = observeModule(entry);
    assert.deepEqual(original, { output, exports: { result: "total 18" } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}
