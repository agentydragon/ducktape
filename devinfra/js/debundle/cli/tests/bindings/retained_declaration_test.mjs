import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedLeaf,
  movedReadingEntry,
  certify,
  previewAfterRefusal,
  refuseMove,
  refuseSchedule,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

// Only cases using Array, String or Object additionally assume stable ECMAScript intrinsics.
const intrinsics = ["--host-promise", "ecmascript"];

function accept(source, units, expected, flags = []) {
  const { entry, operation, out } = stageMove(source, units, movedLeaf);
  const verdict = certify(entry, operation, out, flags);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: expected });
  }
}

function refuse(source, units, reason, layout) {
  assert.match(refuseMove(source, units, layout).reason, reason);
}

// Keep the reader in the entry in both layouts. The let writer must follow
// its declaration into the new module when the declaration moves.
for (const [kind, declaration, reader, expected, flags, units = [0, 1]] of [
  ["`new C()`", "const b = new Array(a, a);", "export const result = b;", { result: [2, 2] }, intrinsics],
  [
    "object literal that calls",
    "const b = { x: a, y: String(a) };",
    "export const result = b;",
    { result: { x: 2, y: "2" } },
    intrinsics,
  ],
  ["function expression", "const f = function () { return a + 1; };", "export const result = f();", { result: 3 }],
  [
    "async arrow",
    "const f = async () => a + 1;",
    "export let result; f().then(value => { result = value; });",
    { result: 3 },
  ],
  ["destructuring", "const { x, y: [z] } = { x: a, y: [a + 1] };", "export const result = [x, z];", { result: [2, 3] }],
  [
    "`let` with a non-primitive initializer",
    "let b = [a]; b = [...b, a];",
    "export const result = b;",
    { result: [2, 2] },
    [],
    [0, 1, 2],
  ],
  ["template literal with an expression", "const b = `v${a}`;", "export const result = b;", { result: "v2" }],
]) {
  const source = `const a = 2; ${declaration} ${reader}`;
  test(`move a constant past a retained ${kind}`, () => accept(source, [0], expected, flags));
  test(`move a ${kind} with the constant it reads`, () => accept(source, units, expected, flags));
}

test("move an arrow with an opaque body with the constant it reads", () => {
  accept(
    "const a = 2; const f = (o) => { let n = 0; for (const k in o) n += o[k] * a; return n; }; export const result = f({ x: 1, y: 2 });",
    [0, 1],
    { result: 6 }
  );
});

test("move a generator function expression with the constant it reads", () => {
  const { entry, operation, out } = stageMove(
    "const a = 2; const g = function* () { yield a; }; export const result = [...g()];",
    [0, 1],
    movedLeaf
  );
  const verdict = previewAfterRefusal([entry, operation, out], {
    reason: "resuming a generator requires suspension semantics",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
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
      [0, 1, 2, 3, 4, 5],
      { log: [first, "new 2"], b, c: { v: 2 }, values: [1, 2] }
    );
  });
  test(`refuse to move a ${kind} ahead of an effect`, () => {
    refuse(
      `${prologue} const a = 1; log.push("effect"); ${declaration} export { log, b };`,
      [0, 1, 2, 3, 5],
      /statement 4 of entry\.mjs and statement 5 of entry\.mjs \(`b`\) may change places/,
      movedLeaf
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
  const { entry, operation, out } = stageMove(source, [2], movedReadingEntry);
  const refused = strictRefusal([entry, operation, out]);
  assert.ok(refused.refusal.scheduleFailure, refused.reason);
  assert.deepEqual(observeModule(entry), { output: "", exports: { b: [null], c: 2, last: 2 } });
});

test("refuse a reader of one destructured name moved away from its declaration", () => {
  refuse(
    "const { x, y } = { x: 1, y: 2 }; const a = [y]; export { a, x };",
    [1],
    /entry exports resolve to different linked cells; extra 1: "y"/,
    movedReadingEntry
  );
});

// CoreJS lowers none of these, so each runs as unknown code that its neighbours can still move around.
for (const [kind, prologue, declaration, seen, expected] of [
  ["object rest pattern", "", "const { x, ...others } = { x: 1, y: 2, z: 3 };", "others", { y: 2, z: 3 }],
  [
    "constructor with an array rest parameter",
    "class Base {}",
    "class Item extends Base { constructor(...[v]) { super(); this.v = v; } }",
    "new Item(4).v",
    4,
  ],
  [
    "constructor that calls `super` in an arrow",
    "class Base {}",
    "class Item extends Base { constructor() { const start = () => super(); start(); this.v = 5; } }",
    "new Item().v",
    5,
  ],
  ["`let` with two object rest patterns", "", "let { ...p } = { x: 1 }, { ...q } = p;", "q", { x: 1 }],
  ["class under a computed key", "", 'const table = { ["k"]: class {} };', "table.k.name", "k"],
]) {
  const source = `${prologue} const a = 2; ${declaration} export const seen = ${seen}; export { a };`;
  const constant = prologue ? 1 : 0;

  test(`move a constant past an unread ${kind}`, () => {
    const { entry, operation, out } = stageMove(source, [constant], movedLeaf);
    previewAfterRefusal([entry, operation, out], { reason: "opaque code" });
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      assert.deepEqual(observeModule(file), { output: "", exports: { a: 2, seen: expected } });
    }
  });

  test(`move an unread ${kind} with its contiguous neighbours`, () => {
    const { entry, operation, out } = stageMove(source, prologue ? [0, 1, 2] : [0, 1], movedLeaf);
    previewAfterRefusal([entry, operation, out], { reason: "opaque code" });
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      assert.deepEqual(observeModule(file), { output: "", exports: { a: 2, seen: expected } });
    }
  });

  test(`refuse to move an unread ${kind} ahead of an effect`, () => {
    refuseSchedule(`${prologue} globalThis.effect = 1; ${declaration}`, prologue ? [0, 2] : [1], movedLeaf);
  });
}

for (const [kind, declaration, nullProto] of [
  ["getter and setter", "const b = { get x() { return a; }, set x(v) {} };", false],
  ["`__proto__` entry", "const b = { __proto__: null, a };", true],
]) {
  test(`move an object literal with a ${kind}`, () => {
    accept(
      `const a = 2; ${declaration} export const value = b.x ?? b.a, nullProto = Object.getPrototypeOf(b) === null;`,
      [0, 1],
      { value: 2, nullProto },
      intrinsics
    );
  });
}
