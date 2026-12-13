import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "var_binding");

test("var cells start as undefined, bare var preserves a prior write, and the imports stay live", () => {
  const out = path.join(process.env.TEST_TMPDIR, "var-split");
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "state.mjs"]);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "undefined undefined\n7 true [ 7 ]\n8 true [ 7, 8 ]\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

for (const [name, source, units, reason] of [
  ["redeclarations split between modules", "var x = 1; var x = 2; export { x };", [0], /placement, linkage or scope/],
  ["initializer before an early read", "console.log(value); var value = 1; export { value };", [1], /source order/],
  [
    "writer stranded in the entry",
    "var value = 1; value++; export { value };",
    [0],
    /assignment to imported binding value/,
  ],
  [
    "source-relative initializer",
    "var value = [import.meta.url]; export { value };",
    [0],
    /unit 0 uses import\(\) or import\.meta and must stay/,
  ],
  [
    "hidden lexical read",
    "var value = [function () { return eval('hidden') }]; const hidden = 1; export { value };",
    [0],
    /eval/,
  ],
]) {
  test("refuse " + name, () => {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "var-"));
    const entry = path.join(tmp, "entry.mjs");
    const ops = path.join(tmp, "operations.json");
    const out = path.join(tmp, "split");
    writeFileSync(entry, source);
    writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "value.mjs", units }]));
    const run = spawnSync(process.env.OPERATIONS, [entry, ops, out], { encoding: "utf8" });
    assert.ifError(run.error);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}
