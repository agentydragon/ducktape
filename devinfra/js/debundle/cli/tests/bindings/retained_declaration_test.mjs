import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, previewAfterRefusal, strictRefusal } from "../../check_move.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

// Only cases using Array, String or Object additionally assume stable ECMAScript intrinsics.
const intrinsics = { builtins: ["ecmascript"] };

function accept(source, members, expected, host, sourceMatches = []) {
  const staged = stageSelectorSpec(source, [{ id: "moved", members, sourceMatches }], { host });
  const { entry, out } = staged;
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: expected });
  }
}

function refuse(source, members, reason, imports = []) {
  const staged = stageSelectorSpec(source, [{ id: "moved", members, imports }]);
  assert.match(strictRefusal(staged.args).reason, reason);
}

// Keep the reader in the entry in both layouts. The let writer must follow
// its declaration into the new module when the declaration moves.
for (const [kind, declaration, reader, expected, host, both, sourceMatches] of [
  ["`new C()`", "const b = new Array(a, a);", "export const result = b;", { result: [2, 2] }, intrinsics, ["a", "b"]],
  [
    "object literal that calls",
    "const b = { x: a, y: String(a) };",
    "export const result = b;",
    { result: { x: 2, y: "2" } },
    intrinsics,
    ["a", "b"],
  ],
  [
    "function expression",
    "const f = function () { return a + 1; };",
    "export const result = f();",
    { result: 3 },
    undefined,
    ["a", "f"],
  ],
  [
    "async arrow",
    "const f = async () => a + 1;",
    "export let result; f().then(value => { result = value; });",
    { result: 3 },
    undefined,
    ["a", "f"],
  ],
  [
    "destructuring",
    "const { x, y: [z] } = { x: a, y: [a + 1] };",
    "export const result = [x, z];",
    { result: [2, 3] },
    undefined,
    ["a", "x", "z"],
  ],
  [
    "`let` with a non-primitive initializer",
    "let b = [a]; b = [...b, a];",
    "export const result = b;",
    { result: [2, 2] },
    undefined,
    ["a", "b"],
    [{ match: "b = [...b, a];", claimStatement: true }],
  ],
  [
    "template literal with an expression",
    "const b = `v${a}`;",
    "export const result = b;",
    { result: "v2" },
    undefined,
    ["a", "b"],
  ],
]) {
  const source = `const a = 2; ${declaration} ${reader}`;
  test(`move a constant past a retained ${kind}`, () => accept(source, ["a"], expected, host));
  test(`move a ${kind} with the constant it reads`, () => accept(source, both, expected, host, sourceMatches));
}

test("move an arrow with an opaque body with the constant it reads", () => {
  accept(
    "const a = 2; const f = (o) => { let n = 0; for (const k in o) n += o[k] * a; return n; }; export const result = f({ x: 1, y: 2 });",
    ["a", "f"],
    { result: 6 }
  );
});

test("move a generator function expression with the constant it reads", () => {
  const staged = stageSelectorSpec(
    "const a = 2; const g = function* () { yield a; }; export const result = [...g()];",
    [{ id: "moved", members: ["a", "g"] }]
  );
  const { entry, out } = staged;
  const verdict = previewAfterRefusal(staged.args, {
    reason: "resuming a generator requires suspension semantics",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { result: [2] } });
  }
});

// `C` logs when constructed; `note` logs when the object literal calls it.
const prologue =
  "const log = []; function C(v) { log.push(`new ${v}`); this.v = v; } function note(v) { log.push(`note ${v}`); return v; }";
for (const [kind, declaration, first, b] of [
  ["`new C()` with an effectful constructor", "const b = new C(a);", "new 1", { v: 1 }],
  ["object literal that calls an effectful function", "const b = { a, n: note(a) };", "note 1", { a: 1, n: 1 }],
]) {
  test(`move a ${kind} with its contiguous neighbours`, () => {
    accept(
      `${prologue} const a = 1; ${declaration} const c = new C(2); export const values = [b.n ?? b.v, c.v]; export { log, b, c };`,
      ["log", "C", "note", "a", "b", "c"],
      { log: [first, "new 2"], b, c: { v: 2 }, values: [1, 2] }
    );
  });
  test(`refuse to move a ${kind} ahead of an effect`, () => {
    refuse(
      `${prologue} const a = 1; log.push("effect"); ${declaration} export { log, b };`,
      ["log", "C", "note", "a", "b"],
      /statement 4 of entry\.mjs and statement 5 of entry\.mjs \(`b`\) may change places/,
      []
    );
  });
}

test("refuse an effect moved ahead of a retained declaration's effect", () => {
  const source = `
    function mark(x) { mark.last = x; return x; }
    const b = new Array(mark(1));
    const c = mark(2);
    export const last = mark.last;
    export { b, c };
  `;
  const staged = stageSelectorSpec(source, [{ id: "moved", members: ["c"], imports: ["main"] }]);
  const { entry } = staged;
  const refused = strictRefusal(staged.args);
  assert.ok(refused.refusal.scheduleFailure, refused.reason);
  assert.deepEqual(observeModule(entry), { output: "", exports: { b: [null], c: 2, last: 2 } });
});

test("refuse a reader of one destructured name moved away from its declaration", () => {
  refuse(
    "const { x, y } = { x: 1, y: 2 }; const a = [y]; export { a, x };",
    ["a"],
    /entry exports resolve to different linked cells; extra 1: "y"/,
    ["main"]
  );
});

for (const [kind, declaration, nullProto] of [
  ["getter and setter", "const b = { get x() { return a; }, set x(v) {} };", false],
  ["`__proto__` entry", "const b = { __proto__: null, a };", true],
]) {
  test(`move an object literal with a ${kind}`, () => {
    accept(
      `const a = 2; ${declaration} export const value = b.x ?? b.a, nullProto = Object.getPrototypeOf(b) === null;`,
      ["a", "b"],
      { value: 2, nullProto },
      intrinsics
    );
  });
}
