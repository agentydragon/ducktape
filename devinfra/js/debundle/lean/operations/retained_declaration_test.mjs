import assert from "node:assert/strict";
import { appendFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { previewAfterRefusal, refuseMove, stageMove, strictRefusal } from "./check_move.mjs";
import { certifyWindow, windowFlags } from "./exchange_checks.mjs";

const objectLog = { reason: "console.log requires primitive arguments" };
// Only cases using Array, String or Object additionally assume stable ECMAScript intrinsics.
const intrinsics = ["--host-promise", "ecmascript"];

function accept(source, units, { reason, flags = [] } = {}) {
  const { entry, operation, out } = stageMove(source, units);
  const verdict = reason
    ? previewAfterRefusal([...windowFlags(out), ...flags, entry, operation, out], { level: "all-outcomes", reason })
    : certifyWindow(entry, operation, out, flags);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  if (reason === objectLog.reason) {
    assert.deepEqual(verdict.deployment, { version: 1, profile: "window" });
    assert.equal(verdict.reference.world, "deployment");
    assert.equal(verdict.reference.reason, reason);
  }
  const original = observeModule(entry);
  assert.equal(original.error, undefined);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  // The Chromium test imports these exact files after the Node checks.
  if (reason === objectLog.reason && process.env.RETAINED_CONSOLE_CASES) {
    appendFileSync(process.env.RETAINED_CONSOLE_CASES, JSON.stringify({ entry, out }) + "\n");
  }
}

function refuse(source, units, reason) {
  assert.match(refuseMove(source, units).reason, reason);
}

test("a replaced logger can mutate a retained object and throw", () => {
  const source = `const a = 1;
    const x = { n: a };
    console.log = value => { value.n++; throw new RangeError(); };
    console.log(x);`;
  const { entry, operation, out } = stageMove(source, [0]);
  assert.deepEqual(observeModule(entry), { output: "", error: "RangeError" });
  const verdict = strictRefusal([...windowFlags(out), entry, operation, out]);
  assert.equal(verdict.reference.reason, "an object is written to a property of host value console");
});

const kinds = [
  ["`new C()`", "const b = new Array(a, a);", "console.log(b);", { ...objectLog, flags: intrinsics }],
  [
    "object literal that calls",
    "const b = { x: a, y: String(a) };",
    "console.log(b);",
    { ...objectLog, flags: intrinsics },
  ],
  ["function expression", "const f = function () { return a + 1; };", "console.log(f());"],
  ["async arrow", "const f = async () => a + 1;", "f().then(console.log);"],
  ["destructuring", "const { x, y: [z] } = { x: a, y: [a + 1] };", "console.log(x, z);"],
  ["`let` with a non-primitive initializer", "let b = [a];", "b = [...b, a]; console.log(b);", objectLog],
  ["template literal with an expression", "const b = `v${a}`;", "console.log(b);"],
];

for (const [kind, declaration, observe, options] of kinds) {
  test(`move a constant past a retained ${kind}`, () => {
    accept(`const a = 2; ${declaration} ${observe}`, [0], options);
  });
}

// Each declaration moves with the constant it reads; the `let` also with its writer.
for (const [kind, declaration, observe, units, options] of [
  ...kinds
    .filter(([kind]) => !kind.startsWith("`let`"))
    .map(([kind, declaration, observe, options]) => [kind, declaration, observe, [0, 1], options]),
  ["`let` and its writer", "let b = [a]; b = [...b, a];", "console.log(b);", [0, 1, 2], objectLog],
  [
    "arrow with an opaque body",
    "const f = (o) => { let n = 0; for (const k in o) n += o[k] * a; return n; };",
    "console.log(f({ x: 1, y: 2 }));",
    [0, 1],
  ],
  [
    "generator function expression",
    "const g = function* () { yield a; };",
    "console.log([...g()]);",
    [0, 1],
    { reason: "deferred function g: generator invocation requires suspension semantics" },
  ],
]) {
  test(`move a ${kind} with the constant it reads`, () =>
    accept(`const a = 2; ${declaration} ${observe}`, units, options));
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
      [0, 1, 2, 3, 4, 5],
      objectLog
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
        String.raw`unit 5 in \`entry\.mjs\` at 5, then in \`moved\.mjs\` at 4; ` +
        String.raw`module evaluation order \[\`entry\.mjs\`\], then \[\`moved\.mjs\`, \`entry\.mjs\`\]\)`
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
    /import cycle between moved\.mjs and entry\.mjs/,
  ],
]) {
  test("refuse " + name, () => refuse(source, units, reason));
}

for (const [kind, declaration] of [
  ["getter and setter", "const b = { get x() { return a; }, set x(v) {} };"],
  ["`__proto__` entry", "const b = { __proto__: null, a };"],
]) {
  test(`move an object literal with a ${kind}`, () => {
    accept(`const a = 2; ${declaration} console.log(b.x ?? b.a, Object.getPrototypeOf(b) === null);`, [0, 1], {
      flags: intrinsics,
    });
  });
}
