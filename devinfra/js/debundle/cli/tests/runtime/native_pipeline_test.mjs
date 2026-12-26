import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { debundle } from "../../check_move.mjs";

for (const [fixture, flags, mode, output] of [
  ["full_dependency", [], "certified_startup", ""],
  ["stand_in", ["--placement-only"], "placement_only", "total 18\n"],
]) {
  test(`preserve the ${fixture} provider verbatim in ${mode} mode`, () => {
    const input = path.join(import.meta.dirname, "../../fixtures", fixture);
    const entry = path.join(input, "entry.mjs");
    const out = path.join(process.env.TEST_TMPDIR, fixture);
    const args = [...flags, entry, path.join(input, "operations.json"), out];
    const verdict = debundle(args);
    assert.equal(verdict.mode, mode);
    assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
    assert.deepEqual(readFileSync(path.join(out, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
    const original = observeModule(entry);
    assert.deepEqual(original, { output, exports: { result: "total 18" } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}
