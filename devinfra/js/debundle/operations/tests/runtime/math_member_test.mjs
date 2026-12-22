import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const angleLeaf = { target: "angle.mjs", importOrder: [], imports: { "entry.mjs": ["angle.mjs"] } };
const cosineLeaf = { target: "cosine.mjs", importOrder: [], imports: { "entry.mjs": ["cosine.mjs"] } };
const liveLeaf = { target: "live.mjs", importOrder: [], imports: { "entry.mjs": ["live.mjs"] } };
const minLeaf = { target: "min.mjs", importOrder: [], imports: { "entry.mjs": ["min.mjs"] } };
const otherLeaf = { target: "other.mjs", importOrder: [], imports: { "entry.mjs": ["other.mjs"] } };
const savedLeaf = { target: "saved.mjs", importOrder: [], imports: { "entry.mjs": ["saved.mjs"] } };
const workerLeaf = { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "math_member");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, unit, layout, expectedExit, source = entry) {
  return runOperations(["--placement-only", ...flags], unit, layout, expectedExit, source);
}

function runOperations(flags, unit, layout, expectedExit, source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-member-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", units: [unit], ...layout }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, source, operations, out], {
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

for (const promise of ["ecmascript", "native-math-min"]) {
  test(`Math.min moves ahead of the prologue under ${promise}`, () => {
    const { verdict, out } = run(["--host-promise", promise], 1, minLeaf, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "min.mjs"]);
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

test("Math.min stays without a premise on the global Math", () => {
  const { verdict } = run([], 1, minLeaf, 1);
  assert.match(verdict.reason, /unit 1 may throw ahead of units it follows in the source/);
});

for (const [unit, what] of [
  [2, "a Number constant the model does not define (Math.E)"],
  [3, "a call (Math.max(1, 2))"],
  [4, "a key that is not a Math method (Math.tau)"],
]) {
  test(`${what} stays under ecmascript`, () => {
    const { verdict } = run(standard, unit, otherLeaf, 1);
    assert.match(verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
  });
}

test("without a method promise, Math getters keep their observable order", () => {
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
  const { verdict, out } = run([], 1, workerLeaf, 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a shadowed Math binding cannot use evidence about the global Math", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "shadowed-math-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const Math = {get min() { console.log('get'); }}; var x = Math.min; export {x};");
  const { verdict, out } = run(standard, 1, workerLeaf, 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("ecmascript refuses to hoist a Math.min read across a write through an alias", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-alias-write-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const alias = Math; alias.min = () => 7; var saved = Math.min; export {saved};");
  const { verdict, out } = run(standard, 2, savedLeaf, 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("strict startup moves a stored Math.atan2 and calls it by identity", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-angle-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const angle = Math.atan2;
    if (typeof angle !== "function" || angle !== Math.atan2 || angle === Math.abs) throw 1;
    export const quadrant = angle("-0", -1);
    export const negativeZero = Object.is(angle(-0, 1), -0);
    if (quadrant !== -Math.PI || !negativeZero || angle(true, null) !== Math.PI / 2) throw 2;
    `
  );
  const { verdict, out } = runOperations(standard, 0, angleLeaf, 0, source);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const before = observeModule(source);
  assert.deepEqual(before.exports, { quadrant: -Math.PI, negativeZero: true });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);

  const missing = runOperations([], 0, angleLeaf, 1, source);
  assert.deepEqual(missing.verdict.reference.unansweredHostRef, { kind: "binding", name: "Math" });
  assert.equal(existsSync(missing.out), false);
});

test("a NaN first argument cannot hide an effectful second conversion", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-coercion-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, `const angle = Math.atan2; angle(0 / 0, { valueOf() { throw new Error(); } });`);
  assert.deepEqual(observeModule(source), { output: "", error: "Error" });
  const { verdict, out } = runOperations(standard, 0, angleLeaf, 1, source);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reference.reason, /%Math.atan2%/);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("strict startup calls stored trigonometric functions and a square root", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-components-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const cosine = Math.cos;
    const sine = Math.sin;
    const root = Math.sqrt;
    const radius = root("9");
    export const x = radius * cosine(-0);
    export const negativeY = Object.is(radius * sine(-0), -0);
    if (cosine === sine || x !== 3 || !negativeY || !Object.is(root(-0), -0)) throw 1;
    `
  );
  const { verdict, out } = runOperations(standard, 0, cosineLeaf, 0, source);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const before = observeModule(source);
  assert.deepEqual(before.exports, { x: 3, negativeY: true });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
});

test("a computed Math write changes live reads but preserves the saved function", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-write-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const saved = Math.sqrt;
    const alias = Math;
    const key = "sq" + "rt";
    const replacement = x => x + 30;
    alias[key] = replacement;
    var live = Math.sqrt;
    if (live !== replacement || live === saved || Math[key](9) !== 39) throw 1;
    Math.sqrt = 7;
    export const result = [saved(9), live(9), alias[key], Math.cos(0)];
    if (result[0] !== 3 || result[1] !== 39 || result[2] !== 7 || result[3] !== 1) throw 2;
    `
  );
  const before = observeModule(source);
  assert.deepEqual(before.exports, { result: [3, 39, 7, 1] });
  const { verdict, out } = runOperations(standard, 0, savedLeaf, 0, source);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);

  const hoist = runOperations(standard, 5, liveLeaf, 1, source);
  assert.equal(hoist.verdict.status, "rejected");
  assert.equal(existsSync(hoist.out), false);
});
