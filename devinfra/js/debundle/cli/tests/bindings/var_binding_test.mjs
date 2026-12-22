import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { certify, refuseStagedSchedule, strictRefusal } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "var_binding");

test("var cells start as undefined, bare var preserves a prior write, and the imports stay live", () => {
  const out = path.join(process.env.TEST_TMPDIR, "var-split");
  const verdict = certify(path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "state.mjs"]);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "undefined undefined\n7 true [ 7 ]\n8 true [ 7, 8 ]\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

function stage(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "var-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target: "value.mjs", units, importOrder: [], imports: { "entry.mjs": ["value.mjs"] } },
    ])
  );
  return [entry, ops, out];
}

test("refuse to initialize a var before its early read", () => {
  const read = "console.log(value);";
  const init = "var value = 1;";
  const args = stage(read + init + "export { value };", [1]);
  const verdict = refuseStagedSchedule(args, "structural_moved_region_access");
  assert.match(verdict.reason, /cannot exchange units 0 and 1/);
  const entry = args[0];
  assert.deepEqual(observeModule(entry), { output: "undefined\n", exports: { value: 1 } });
  writeFileSync(entry, init + read + "export { value };");
  assert.deepEqual(observeModule(entry), { output: "1\n", exports: { value: 1 } });
});

for (const [name, source, units, reason] of [
  [
    "redeclarations split between modules",
    "var x = 1; var x = 2; export { x };",
    [0],
    /entry exports resolve to different linked cells; .*retargeted 1: "x"/,
  ],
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
]) {
  test("refuse " + name, () => {
    const verdict = strictRefusal(stage(source, units));
    assert.equal(verdict.refusal?.operation, 1);
    assert.match(verdict.reason, reason);
  });
}

test("refuse a hidden lexical read during scope resolution", () => {
  const source = "var value = [function () { return eval('hidden') }]; const hidden = 1; export { value };";
  const verdict = strictRefusal(stage(source, [0]));
  assert.equal(verdict.refusal, undefined);
  assert.match(verdict.reason, /scope resolution does not support direct `eval`/);
});
