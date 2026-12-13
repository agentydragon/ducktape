import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

function split(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "retained-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

function accept(source, units) {
  const { entry, out, run } = split(source, units);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "worker.mjs"]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
}

function refuse(source, units, reason) {
  const { out, run } = split(source, units);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, reason);
  assert.equal(existsSync(out), false);
}

const kinds = [
  ["`new C()`", "const b = new Array(a, a);", "console.log(b);"],
  ["object literal that calls", "const b = { x: a, y: String(a) };", "console.log(b);"],
  ["function expression", "const f = function () { return a + 1; };", "console.log(f());"],
  ["async arrow", "const f = async () => a + 1;", "f().then(console.log);"],
  ["destructuring", "const { x, y: [z] } = { x: a, y: [a + 1] };", "console.log(x, z);"],
  ["`let` with a non-primitive initializer", "let b = [a];", "b = [...b, a]; console.log(b);"],
  ["template literal with an expression", "const b = `v${a}`;", "console.log(b);"],
];

for (const [kind, declaration, observe] of kinds) {
  test(`move a constant past a retained ${kind}`, () => {
    accept(`const a = 2; ${declaration} ${observe}`, [0]);
  });
}

// Each declaration moves with the constant it reads; the `let` also with its writer.
for (const [kind, declaration, observe, units] of [
  ...kinds.filter(([kind]) => !kind.startsWith("`let`")).map((row) => [...row, [0, 1]]),
  ["`let` and its writer", "let b = [a]; b = [...b, a];", "console.log(b);", [0, 1, 2]],
  [
    "arrow with an opaque body",
    "const f = (o) => { let n = 0; for (const k in o) n += o[k] * a; return n; };",
    "console.log(f({ x: 1, y: 2 }));",
    [0, 1],
  ],
  ["generator function expression", "const g = function* () { yield a; };", "console.log([...g()]);", [0, 1]],
]) {
  test(`move a ${kind} with the constant it reads`, () => accept(`const a = 2; ${declaration} ${observe}`, units));
}

// `C` logs when constructed; `note` logs when the object literal calls it.
const prologue =
  "const log = []; function C(v) { log.push(`new ${v}`); this.v = v; } function note(v) { log.push(`note ${v}`); return v; }";
for (const [kind, declaration] of [
  ["`new C()` with an effectful constructor", "const b = new C(a);"],
  ["object literal that calls an effectful function", "const b = { a, n: note(a) };"],
]) {
  test(`move a ${kind} with its contiguous neighbours`, () => {
    accept(
      `${prologue} const a = 1; ${declaration} const c = new C(2); console.log(log, b.n ?? b.v, c.v); export { b, c };`,
      [0, 1, 2, 3, 4, 5]
    );
  });
  test(`refuse to move a ${kind} ahead of an effect`, () => {
    refuse(
      `${prologue} const a = 1; log.push("effect"); ${declaration} console.log(log); export { b };`,
      [0, 1, 2, 3, 5],
      /cannot exchange units 4 and 5; unit 5 may throw ahead of units it follows/
    );
  });
}

test("an exchange refusal names each unit's module and schedule position, and the module orders", () => {
  refuse(
    `${prologue} const a = 1; log.push("effect"); const b = new C(a); console.log(log); export { b };`,
    [0, 1, 2, 3, 5],
    new RegExp(
      String.raw`unit 5 may throw ahead of units it follows in the source \(` +
        String.raw`unit 4 in \`entry\.mjs\` at 4, then in \`entry\.mjs\` at 5; ` +
        String.raw`unit 5 in \`entry\.mjs\` at 5, then in \`worker\.mjs\` at 4; ` +
        String.raw`module evaluation order \[\`entry\.mjs\`\], then \[\`worker\.mjs\`, \`entry\.mjs\`\]\)`
    )
  );
});

for (const [name, source, units, reason] of [
  [
    "an effect moved ahead of a retained declaration's effect",
    "function log(x) { console.log(x); return x; } const b = new Array(log(1)); const c = log(2); export { b, c };",
    [2],
    /cannot exchange units/,
  ],
  [
    "a reader of one destructured name moved away from its declaration",
    "const { x, y } = { x: 1, y: 2 }; const a = [y]; export { a, x };",
    [1],
    /import cycle between worker\.mjs and entry\.mjs/,
  ],
]) {
  test("refuse " + name, () => refuse(source, units, reason));
}

for (const [kind, declaration] of [
  ["getter and setter", "const b = { get x() { return a; }, set x(v) {} };"],
  ["`__proto__` entry", "const b = { __proto__: null, a };"],
]) {
  test(`move an object literal with a ${kind}`, () => {
    accept(`const a = 2; ${declaration} console.log(b.x ?? b.a, Object.getPrototypeOf(b) === null);`, [0, 1]);
  });
}
