import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { runSpec } from "../../cli_fixture.mjs";

for (const [fixture, flags, mode, output] of [
  ["full_dependency", [], "certified_startup", ""],
  ["stand_in", ["--placement-only"], "placement_only", "total 18\n"],
]) {
  test(`preserve the ${fixture} provider verbatim in ${mode} mode`, () => {
    const input = path.join(import.meta.dirname, "../../fixtures", fixture);
    let entry;
    let out;
    let verdict;
    if (mode === "certified_startup") {
      ({ entry, out, verdict } = runSpec(fixture, { chunks: ["dependency=dependency.mjs"] }));
    } else {
      entry = path.join(input, "entry.mjs");
      out = path.join(process.env.TEST_TMPDIR, fixture);
      verdict = debundle([
        ...flags,
        "--lower-all",
        "--spec-config",
        path.join(input, "config.yaml"),
        "--modules-root",
        path.join(input, "modules"),
        "--chunk",
        "main=entry.mjs",
        "--chunk",
        "dependency=dependency.mjs",
        entry,
        out,
      ]);
    }
    assert.equal(verdict.mode, mode);
    assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "main/scale.mjs"]);
    assert.deepEqual(readFileSync(path.join(out, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
    const original = observeModule(entry);
    assert.deepEqual(original, { output, exports: { result: "total 18" } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}
