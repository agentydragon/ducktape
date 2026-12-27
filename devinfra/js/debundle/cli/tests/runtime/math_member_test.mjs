import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "math_member");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(selectors, owner, expectedExit, source = entry, host) {
  return runSelectors(selectors, owner, expectedExit, source, { host, placementOnly: true });
}

function runSelectors(selectors, owner, expectedExit, source, { host, placementOnly = false } = {}) {
  const sourceText = readFileSync(source, "utf8");
  const spec = stageSpec(
    sourceText,
    selectors.map((name) => binding(name)),
    { owner, host }
  );
  const verdict = debundle(specArgs(spec, placementOnly ? ["--placement-only"] : []), expectedExit);
  return { verdict, out: spec.out };
}

test("the fixture logs the prologue, then the Math reads", () => {
  assert.deepEqual(original, { output: "prologue\n1 true 2.718281828459045 2 undefined\n", exports: {} });
});

test("Math.min stays without a premise on the global Math", () => {
  const { verdict } = run(["MIN"], "min", 1);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

for (const [name, what] of [
  ["E", "a Number constant the model does not define (Math.E)"],
  ["MAX", "a call (Math.max(1, 2))"],
  ["TAU", "a key that is not a Math method (Math.tau)"],
]) {
  test(`${what} stays under ecmascript`, () => {
    const { verdict } = run([name], "other", 1, entry, { builtins: ["ecmascript"] });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
  const { verdict, out } = run(["b"], "worker", 1, source);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a shadowed Math binding cannot use evidence about the global Math", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "shadowed-math-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const Math = {get min() { console.log('get'); }}; var x = Math.min; export {x};");
  const { verdict, out } = run(["x"], "worker", 1, source, { builtins: ["ecmascript"] });
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a bare Array assignment preserves a saved constructor and changes fresh reads", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "array-binding-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const saved = Array;
    Array = 12345;
    var fresh = Array;
    export const result = [saved(3).length, fresh, typeof Array];
    if (result[0] !== 3 || result[1] !== 12345 || result[2] !== "number") throw 1;
    `
  );
  const host = { builtins: ["ecmascript"] };
  const { verdict, out } = runSelectors(["saved"], "saved", 0, source, { host });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const before = observeModule(source);
  assert.deepEqual(before.exports, { result: [3, 12345, "number"] });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
  const hoist = run(["fresh"], "fresh", 1, source, host);
  assert.equal(hoist.verdict.status, "rejected");
  assert.equal(existsSync(hoist.out), false);
});

test("startup preserves a saved Math.min across an alias write", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-min-write-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const saved = Math.min;
    const alias = Math;
    const replacement = () => 7;
    alias.min = replacement;
    const fresh = Math.min;
    export const result = [saved(3, 5), fresh(), alias.min === replacement];
    if (result[0] !== 3 || result[1] !== 7 || !result[2]) throw 1;
    `
  );
  const { verdict, out } = runSelectors(["saved"], "saved", 0, source, { host: { builtins: ["ecmascript"] } });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const before = observeModule(source);
  assert.deepEqual(before.exports, { result: [3, 7, true] });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
});

test("ecmascript refuses to hoist a Math.min read across a write through an alias", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-alias-write-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const alias = Math; alias.min = () => 7; var saved = Math.min; export {saved};");
  const { verdict, out } = run(["saved"], "saved", 1, source, { builtins: ["ecmascript"] });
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
  const { verdict, out } = runSelectors(["angle"], "angle", 0, source, { host: { builtins: ["ecmascript"] } });
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const before = observeModule(source);
  assert.deepEqual(before.exports, { quadrant: -Math.PI, negativeZero: true });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);

  const missing = runSelectors(["angle"], "angle", 1, source);
  assert.deepEqual(missing.verdict.reference.unansweredHostRef, { kind: "binding", name: "Math" });
  assert.equal(existsSync(missing.out), false);
});

test("a NaN first argument cannot hide an effectful second conversion", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-coercion-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, `const angle = Math.atan2; angle(0 / 0, { valueOf() { throw new Error(); } });`);
  assert.deepEqual(observeModule(source), { output: "", error: "Error" });
  const { verdict, out } = runSelectors(["angle"], "angle", 1, source, { host: { builtins: ["ecmascript"] } });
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
  const { verdict, out } = runSelectors(["cosine"], "cosine", 0, source, { host: { builtins: ["ecmascript"] } });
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
  const { verdict, out } = runSelectors(["saved"], "saved", 0, source, { host: { builtins: ["ecmascript"] } });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);

  const hoist = runSelectors(["live"], "live", 1, source, { host: { builtins: ["ecmascript"] } });
  assert.equal(hoist.verdict.status, "rejected");
  assert.equal(existsSync(hoist.out), false);
});
