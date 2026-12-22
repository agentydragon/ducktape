import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

function run(first, second, importOrder) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "allocation-"));
  const source = path.join(dir, "entry.mjs");
  const ops = path.join(dir, "ops.json");
  const out = path.join(dir, "out");
  writeFileSync(source, `export const a = ${first}; export const b = ${second}; export const same = a === b;`);
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target: "b.mjs", units: [1], importOrder, imports: { "entry.mjs": ["b.mjs"] } },
    ])
  );
  const result = spawnSync(process.env.OPERATIONS, [source, ops, out], { encoding: "utf8" });
  const v = JSON.parse(result.stdout);
  return { result, v, out, source };
}
function observe(entry) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(
    consumer,
    `
    import { a, b, same } from "./entry.mjs";
    export const before = [b.length, 0 in b, 1 in b, b[2], same, a === b];
    b[0] = 7;
    export const changed = [b[0], a[0] === 7];
  `
  );
  return observeModule(consumer);
}

for (const [a, b] of [
  ["[1]", "[,,3]"],
  ["{x:1}", "[,,3]"],
  ["[,,3]", "[,,3]"],
]) {
  test(a + " / " + b, () => {
    const { result, v, out, source } = run(a, b, []);
    assert.equal(result.status, 0, JSON.stringify({ reason: v.reason, status: v.status, level: v.guarantee }));
    assert.equal(v.guarantee, "all-outcomes");
    assert.equal(v.certificateStartup.candidateCertifiedNormal, true);
    assert.ok(existsSync(path.join(out, "b.mjs")));
    const original = observe(source);
    assert.deepEqual(original.exports, { before: [3, false, false, 3, false, false], changed: [7, false] });
    assert.deepEqual(observe(path.join(out, "entry.mjs")), original);
  });
}
test("refuse a sparse literal that reads the allocation it would cross", () => {
  const { result, v, out } = run("[1]", "[,a]", ["entry.mjs"]);
  assert.equal(result.status, 1);
  assert.equal(v.status, "rejected");
  assert.equal(existsSync(out), false);
});
