import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "math_member");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, unit, target, expectedExit, source = entry) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-member-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target, units: [unit] }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, source, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

const standard = ["--host-promise", "ecmascript"];

test("the fixture logs the prologue, then the Math reads", () => {
  assert.deepEqual(original, { output: "prologue\n1 true 2.718281828459045 2 undefined\n", exports: {} });
});

test("Math.min moves ahead of the prologue with binding and property evidence", () => {
  const { verdict, out } = run([...standard, "--host-promise", "native-math-min"], 1, "min.mjs", 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "min.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("Math.min stays without a premise on the global Math", () => {
  const { verdict } = run([], 1, "min.mjs", 1);
  assert.match(verdict.reason, /unit 1 may throw ahead of units it follows in the source/);
});

for (const [unit, what] of [
  [2, "a Number constant the model does not define (Math.E)"],
  [3, "a call (Math.max(1, 2))"],
  [4, "a key that is not a Math method (Math.tau)"],
]) {
  test(`${what} stays under ecmascript`, () => {
    const { verdict } = run(standard, unit, "other.mjs", 1);
    assert.match(verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
  });
}

test("an unreplaced Math can have writable method getters with observable ordering", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-getters-"));
  const source = path.join(dir, "entry.mjs");
  const host = path.join(dir, "preload.mjs");
  writeFileSync(source, "var a = Math.max; var b = Math.min; export {a, b};");
  writeFileSync(
    host,
    `
    for (const key of ["min", "max"]) {
      const value = Math[key];
      Object.defineProperty(Math, key, {configurable: true, get() { process.stdout.write(key + " "); return value; }});
    }`
  );
  assert.equal(observeModule(source, host).output, "max min ");
  const { verdict, out } = run(standard, 1, "worker.mjs", 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a shadowed Math binding cannot use evidence about the global Math", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "shadowed-math-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const Math = {get min() { console.log('get'); }}; var x = Math.min; export {x};");
  const { verdict, out } = run(["--host-promise", "native-math-min"], 1, "worker.mjs", 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});
